package network

// Client tests (issue #69): the fake Run records argv and replays
// scripted output, so every method gets exercised through the full
// build → run → map → parse path, and the production Run gets covered
// with harmless real commands instead of mocks.

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

// scripted is one queued Run response.
type scripted struct {
	stdout string
	stderr string
	err    error
}

// fakeRunner records every argv it was handed and replays the script
// in order; an exhausted script answers success with empty output.
type fakeRunner struct {
	calls [][]string
	out   []scripted
}

func (f *fakeRunner) run(_ context.Context, argv []string) (string, string, error) {
	f.calls = append(f.calls, argv)
	if len(f.out) == 0 {
		return "", "", nil
	}
	s := f.out[0]
	f.out = f.out[1:]
	return s.stdout, s.stderr, s.err
}

// newTestClient wires an appliance-path client (Sudo true) to a fresh
// fake: recorded argv must therefore carry the "sudo -n" prefix.
func newTestClient() (*Client, *fakeRunner) {
	r := &fakeRunner{}
	c := NewClient(Options{
		Sudo: true,
		LookPath: func() (string, string, error) {
			return "/usr/bin/nmcli", "/usr/bin/sudo", nil
		},
		Run:     r.run,
		Timeout: time.Second,
	})
	return c, r
}

func TestClientStatusRadio(t *testing.T) {
	ctx := context.Background()

	t.Run("status", func(t *testing.T) {
		c, r := newTestClient()
		r.out = []scripted{{stdout: "running:connected:full\n"}}
		got, err := c.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if want := (Status{Running: true, State: "connected", Connectivity: "full"}); got != want {
			t.Errorf("Status = %+v, want %+v", got, want)
		}
		want := []string{"sudo", "-n", nmcliPath, "-t", "-f", "RUNNING,STATE,CONNECTIVITY", "general", "status"}
		if !reflect.DeepEqual(r.calls[0], want) {
			t.Errorf("argv =\n%q\nwant\n%q", r.calls[0], want)
		}
	})

	t.Run("radio", func(t *testing.T) {
		c, r := newTestClient()
		r.out = []scripted{{stdout: "enabled\n"}}
		got, err := c.Radio(ctx)
		if err != nil {
			t.Fatalf("Radio: %v", err)
		}
		if got != RadioOn {
			t.Errorf("Radio = %v, want RadioOn", got)
		}
		want := []string{"sudo", "-n", nmcliPath, "-t", "radio", "wifi"}
		if !reflect.DeepEqual(r.calls[0], want) {
			t.Errorf("argv =\n%q\nwant\n%q", r.calls[0], want)
		}
	})

	t.Run("set radio on and off", func(t *testing.T) {
		c, r := newTestClient()
		if err := c.SetRadio(ctx, true); err != nil {
			t.Fatalf("SetRadio(true): %v", err)
		}
		if err := c.SetRadio(ctx, false); err != nil {
			t.Fatalf("SetRadio(false): %v", err)
		}
		on := []string{"sudo", "-n", nmcliPath, "radio", "wifi", "on"}
		off := []string{"sudo", "-n", nmcliPath, "radio", "wifi", "off"}
		if !reflect.DeepEqual(r.calls[0], on) || !reflect.DeepEqual(r.calls[1], off) {
			t.Errorf("argv =\n%q\nwant on  %q\nwant off %q", r.calls, on, off)
		}
	})

	t.Run("set radio maps NM being down", func(t *testing.T) {
		c, r := newTestClient()
		r.out = []scripted{{
			stderr: "Error: NetworkManager is not running.",
			err:    runnerError{code: 4},
		}}
		if err := c.SetRadio(ctx, true); !IsNotRunning(err) {
			t.Fatalf("want nm_not_running, got %v", err)
		}
	})
}

func TestClientLists(t *testing.T) {
	ctx := context.Background()

	t.Run("devices", func(t *testing.T) {
		c, r := newTestClient()
		r.out = []scripted{{stdout: readFixture(t, "device_status.txt")}}
		got, err := c.Devices(ctx)
		if err != nil {
			t.Fatalf("Devices: %v", err)
		}
		if len(got) != 3 || got[0].Interface != "wlan0" || got[2].Connection != "" {
			t.Errorf("devices = %+v", got)
		}
		want := []string{"sudo", "-n", nmcliPath, "-t", "-f", "DEVICE,TYPE,STATE,CONNECTION", "device", "status"}
		if !reflect.DeepEqual(r.calls[0], want) {
			t.Errorf("argv =\n%q\nwant\n%q", r.calls[0], want)
		}
	})

	t.Run("connections", func(t *testing.T) {
		c, r := newTestClient()
		r.out = []scripted{{stdout: readFixture(t, "connections.txt")}}
		got, err := c.Connections(ctx)
		if err != nil {
			t.Fatalf("Connections: %v", err)
		}
		if len(got) != 3 || got[2].Device != "" {
			t.Errorf("connections = %+v", got)
		}
		want := []string{"sudo", "-n", nmcliPath, "-t", "-f", "NAME,UUID,TYPE,DEVICE", "connection", "show"}
		if !reflect.DeepEqual(r.calls[0], want) {
			t.Errorf("argv =\n%q\nwant\n%q", r.calls[0], want)
		}
	})

	t.Run("wifi list honors the rescan argument", func(t *testing.T) {
		c, r := newTestClient()
		r.out = []scripted{
			{stdout: readFixture(t, "wifi_list_normal.txt")},
			{},
		}
		aps, err := c.ListAPs(ctx, false)
		if err != nil {
			t.Fatalf("ListAPs: %v", err)
		}
		if len(aps) != 3 || aps[0].SSID != "CorpNet" || !aps[0].InUse {
			t.Errorf("aps = %+v", aps)
		}
		fields := []string{"-t", "-f", "SSID,BSSID,SIGNAL,SECURITY,ACTIVE,IN-USE", "device", "wifi", "list"}
		cache := append([]string{"sudo", "-n", nmcliPath}, append(fields, "--rescan", "no")...)
		if !reflect.DeepEqual(r.calls[0], cache) {
			t.Errorf("argv =\n%q\nwant\n%q", r.calls[0], cache)
		}
		if _, err := c.ListAPs(ctx, true); err != nil {
			t.Fatalf("ListAPs(rescan): %v", err)
		}
		rescan := append([]string{"sudo", "-n", nmcliPath}, append(fields, "--rescan", "yes")...)
		if !reflect.DeepEqual(r.calls[1], rescan) {
			t.Errorf("argv =\n%q\nwant\n%q", r.calls[1], rescan)
		}
	})
}

func TestClientConnectDisconnect(t *testing.T) {
	ctx := context.Background()
	const upper = "DEADBEEF-0000-4000-8000-AAAAAAAAAAAA"
	const lower = "deadbeef-0000-4000-8000-aaaaaaaaaaaa"

	c, r := newTestClient()
	if err := c.Connect(ctx, upper); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if err := c.Disconnect(ctx, lower); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	want := [][]string{
		{"sudo", "-n", nmcliPath, "connection", "up", "uuid", lower},
		{"sudo", "-n", nmcliPath, "connection", "down", "uuid", lower},
	}
	if !reflect.DeepEqual(r.calls, want) {
		t.Errorf("calls =\n%q\nwant\n%q", r.calls, want)
	}

	t.Run("garbage uuid never reaches the runner", func(t *testing.T) {
		c, r := newTestClient()
		err := c.Connect(ctx, "nope; rm -rf /")
		if !IsFailed(err) {
			t.Fatalf("want nm_failed for a rejected uuid, got %v", err)
		}
		var e *Error
		if !errors.As(err, &e) || e.Op != opConnect {
			t.Fatalf("error must be an *Error naming the connect op: %v", err)
		}
		if !strings.Contains(e.Err.Error(), "uuid") {
			t.Errorf("detail must name the field: %v", e.Err)
		}
		if len(r.calls) != 0 {
			t.Errorf("runner saw %d calls, want 0 — argv was never built", len(r.calls))
		}
	})
}

func TestClientFailureMapping(t *testing.T) {
	ctx := context.Background()

	t.Run("missing install is unavailable everywhere", func(t *testing.T) {
		missing := NewClient(Options{
			Sudo: true,
			LookPath: func() (string, string, error) {
				return "", "", fmt.Errorf("nmcli: %w", exec.ErrNotFound)
			},
			Run: func(context.Context, []string) (string, string, error) {
				return "", "", fmt.Errorf("exec: %q: %w", nmcliPath, exec.ErrNotFound)
			},
		})
		if missing.Available(ctx) {
			t.Error("Available must be false when LookPath fails")
		}
		if _, err := missing.Status(ctx); !IsUnavailable(err) {
			t.Errorf("Status = %v, want nm_unavailable", err)
		}
		if err := missing.SetRadio(ctx, true); !IsUnavailable(err) {
			t.Errorf("SetRadio = %v, want nm_unavailable", err)
		}

		c, _ := newTestClient()
		if !c.Available(ctx) {
			t.Error("Available must be true when LookPath succeeds")
		}
	})

	t.Run("a wedged nmcli fails with the deadline wrapped", func(t *testing.T) {
		c, r := newTestClient()
		r.out = []scripted{{err: fmt.Errorf("%w: signal: killed", context.DeadlineExceeded)}}
		_, err := c.ListAPs(ctx, true)
		if !IsFailed(err) {
			t.Fatalf("want nm_failed, got %v", err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Error("the deadline must stay findable in the wrapped error")
		}
	})

	t.Run("a contract break in the output is nm_failed", func(t *testing.T) {
		c, r := newTestClient()
		r.out = []scripted{{stdout: "running:connected\n"}}
		_, err := c.Status(ctx)
		if !IsFailed(err) {
			t.Fatalf("wrong field count must surface as nm_failed, got %v", err)
		}
	})

	t.Run("a client bypassing NewClient degrades, never panics", func(t *testing.T) {
		var zero Client
		if zero.Available(ctx) {
			t.Error("a client without a LookPath is not Available")
		}
		if _, err := zero.Status(ctx); !IsFailed(err) {
			t.Errorf("unconfigured client = %v, want nm_failed", err)
		}
	})
}

func TestNewClientFillsProductionDefaults(t *testing.T) {
	c := NewClient(Options{})
	if c.opts.LookPath == nil || c.opts.Run == nil {
		t.Error("nil Options fields must become production defaults")
	}
	if c.opts.Timeout != DefaultTimeout {
		t.Errorf("Timeout = %v, want %v", c.opts.Timeout, DefaultTimeout)
	}
	direct := NewClient(Options{Sudo: true})
	if !direct.opts.Sudo {
		t.Error("Sudo must survive defaulting; it selects the sudoers-shaped argv")
	}
	r := &fakeRunner{}
	cust := NewClient(Options{Run: r.run})
	if cust.opts.Run == nil || cust.opts.LookPath == nil {
		t.Error("a custom Run must be kept and a custom-less LookPath filled")
	}
	if cust.opts.Timeout != DefaultTimeout {
		t.Errorf("Timeout = %v, want the default", cust.opts.Timeout)
	}
}

func TestProductionLookPathThroughSeam(t *testing.T) {
	orig := lookPath
	defer func() { lookPath = orig }()

	installed := func(name string) (string, error) {
		if name == sudoBinary {
			return "/usr/bin/sudo", nil
		}
		return "/usr/bin/nmcli", nil
	}

	// Both binaries present: the appliance probe returns both paths.
	lookPath = installed
	nm, su, err := NewExecOptions(true).LookPath()
	if err != nil || nm != "/usr/bin/nmcli" || su != "/usr/bin/sudo" {
		t.Fatalf("probe = (%q, %q, %v); want both paths, no error", nm, su, err)
	}

	// Missing sudo is fatal on the appliance path even with nmcli.
	lookPath = func(name string) (string, error) {
		if name == sudoBinary {
			return "", exec.ErrNotFound
		}
		return "/usr/bin/nmcli", nil
	}
	if _, _, err := NewExecOptions(true).LookPath(); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("sudo-less appliance = %v, want ErrNotFound", err)
	}

	// Without Sudo nobody asks for sudo.
	_, su, err = NewExecOptions(false).LookPath()
	if err != nil {
		t.Fatalf("probe without sudo: %v", err)
	}
	if su != "" {
		t.Errorf("sudo path = %q without Sudo, want empty", su)
	}

	// Missing nmcli is fatal either way.
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	if _, _, err := NewExecOptions(false).LookPath(); !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("nmcli-less probe = %v, want ErrNotFound", err)
	}
}

func TestProductionRunRealCommands(t *testing.T) {
	ctx := context.Background()
	o := NewExecOptions(false)

	stdout, _, err := o.Run(ctx, []string{"sh", "-c", "echo hi"})
	if err != nil {
		t.Fatalf("production Run on a working command: %v", err)
	}
	if !strings.Contains(stdout, "hi") {
		t.Errorf("stdout = %q, want it to contain hi", stdout)
	}

	_, stderr, err := o.Run(ctx, []string{"sh", "-c", "echo oops >&2; exit 3"})
	if err == nil {
		t.Fatal("production Run on exit 3 must return an error")
	}
	if !strings.Contains(stderr, "oops") {
		t.Errorf("stderr = %q, want the command's oops", stderr)
	}
	var ec exitCoder
	if !errors.As(err, &ec) || ec.ExitCode() != 3 {
		t.Errorf("the exit code must stay recoverable for classifyRun: %v", err)
	}

	if _, _, err := o.Run(ctx, nil); err == nil {
		t.Error("an empty argv must be refused")
	}

	_, _, err = o.Run(ctx, []string{"definitely-not-installed-xyzzy", "status"})
	if err == nil {
		t.Fatal("production Run on a missing binary must fail")
	}
	if e := classifyRun(opStatus, err, ""); !IsUnavailable(e) {
		t.Errorf("missing binary must classify as nm_unavailable, got %v", e)
	}
}

func TestProductionRunShortTimeout(t *testing.T) {
	// The wedged-command shape: runProduction must surface the
	// deadline itself, and must not wait for the five seconds the
	// (fictional, NM-like) command would have taken.
	o := NewExecOptions(false)
	o.Timeout = 50 * time.Millisecond
	o.Run = o.runProduction // rebind the method value so the short timeout is in effect

	start := time.Now()
	_, _, err := o.Run(context.Background(), []string{"sleep", "5"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want context.DeadlineExceeded, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("deadline did not cut the command short: %v elapsed", elapsed)
	}
}

func TestProductionRunDefaultsZeroTimeout(t *testing.T) {
	// A hand-built Options with no Timeout still runs bounded, not
	// unbounded: the zero falls back to DefaultTimeout.
	o := NewExecOptions(false)
	o.Timeout = 0
	o.Run = o.runProduction
	stdout, _, err := o.Run(context.Background(), []string{"sh", "-c", "echo ok"})
	if err != nil {
		t.Fatalf("zero timeout must fall back to the default, got: %v", err)
	}
	if !strings.Contains(stdout, "ok") {
		t.Errorf("stdout = %q, want ok", stdout)
	}
}
