package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fakeChecks() Checks {
	return Checks{} // empty: every probe is nil
}

func TestWritableDir(t *testing.T) {
	t.Run("ok temp dir", func(t *testing.T) {
		dir := t.TempDir()
		if err := writableDir(dir); err != nil {
			t.Fatalf("writableDir: %v", err)
		}
	})
	t.Run("missing dir", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "nope")
		err := writableDir(dir)
		if err == nil {
			t.Fatal("expected error for missing dir")
		}
	})
	t.Run("not a directory", func(t *testing.T) {
		tmp := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(tmp, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := writableDir(tmp)
		if err == nil {
			t.Fatal("expected error for non-directory")
		}
	})
}

func TestFatalChecks(t *testing.T) {
	t.Run("missing state dir", func(t *testing.T) {
		c := fakeChecks()
		dir := filepath.Join(t.TempDir(), "no-such-dir")
		check := c.CheckStateDir(filepath.Join(dir, "state.db"))
		if check.Severity != SeverityFatal {
			t.Fatalf("severity = %v, want fatal", check.Severity)
		}
		if check.Name != "state_dir" {
			t.Fatalf("name = %q", check.Name)
		}
	})
	t.Run("missing spool dir", func(t *testing.T) {
		c := fakeChecks()
		dir := filepath.Join(t.TempDir(), "no-such-dir")
		check := c.CheckSpoolDir(dir)
		if check.Severity != SeverityFatal {
			t.Fatalf("severity = %v, want fatal", check.Severity)
		}
	})
	t.Run("state dir ok", func(t *testing.T) {
		c := fakeChecks()
		check := c.CheckStateDir(filepath.Join(t.TempDir(), "state.db"))
		if check.Severity != SeverityOK {
			t.Fatalf("severity = %v, want ok: %v", check.Severity, check.Message)
		}
	})
}

func TestDegradedChecks(t *testing.T) {
	t.Run("scanimage missing", func(t *testing.T) {
		c := Checks{LookPath: func(string) (string, error) { return "", errors.New("not found") }}
		check := c.CheckScanimage()
		if check.Severity != SeverityDegraded {
			t.Fatalf("severity = %v", check.Severity)
		}
		if check.Message != SentenceScanNotInstalled {
			t.Fatalf("message = %q", check.Message)
		}
	})
	t.Run("scanimage present", func(t *testing.T) {
		c := Checks{LookPath: func(string) (string, error) { return "/usr/bin/scanimage", nil }}
		check := c.CheckScanimage()
		if check.Severity != SeverityOK {
			t.Fatalf("severity = %v", check.Severity)
		}
	})
	t.Run("tesseract missing", func(t *testing.T) {
		c := Checks{LookPath: func(string) (string, error) { return "", errors.New("not found") }}
		check := c.CheckTesseract()
		if check.Severity != SeverityDegraded {
			t.Fatalf("severity = %v", check.Severity)
		}
		if check.Message != SentenceOCRUnavailable {
			t.Fatalf("message = %q", check.Message)
		}
	})
	t.Run("no device", func(t *testing.T) {
		c := Checks{HasDevice: func() (bool, error) { return false, nil }}
		check := c.CheckDevice()
		if check.Severity != SeverityDegraded {
			t.Fatalf("severity = %v", check.Severity)
		}
		if check.Message != SentenceNoScanner {
			t.Fatalf("message = %q", check.Message)
		}
	})
	t.Run("device present", func(t *testing.T) {
		c := Checks{HasDevice: func() (bool, error) { return true, nil }}
		check := c.CheckDevice()
		if check.Severity != SeverityOK {
			t.Fatalf("severity = %v", check.Severity)
		}
	})
	t.Run("device probe error", func(t *testing.T) {
		c := Checks{HasDevice: func() (bool, error) { return false, errors.New("boom") }}
		check := c.CheckDevice()
		if check.Severity != SeverityDegraded {
			t.Fatalf("severity = %v", check.Severity)
		}
	})
}

func TestDestinationCheck(t *testing.T) {
	t.Run("reachable", func(t *testing.T) {
		probed := 0
		c := Checks{ProbeTCP: func(host string, port int, timeout time.Duration) error {
			probed++
			return nil
		}}
		d := Destination{Name: "Paperless", Type: DestinationPaperless, BaseURL: "https://paperless.example"}
		check := c.CheckDestination(d)
		if check.Severity != SeverityOK {
			t.Fatalf("severity = %v", check.Severity)
		}
		if probed != 1 {
			t.Fatalf("probes = %d", probed)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		var gotHost string
		var gotPort int
		c := Checks{ProbeTCP: func(host string, port int, timeout time.Duration) error {
			gotHost, gotPort = host, port
			return errors.New("refused")
		}}
		d := Destination{Name: "Archive", Type: DestinationSFTP, Host: "files.example", Port: 22}
		check := c.CheckDestination(d)
		if check.Severity != SeverityDegraded {
			t.Fatalf("severity = %v", check.Severity)
		}
		if check.Message != SentenceJobsQueued {
			t.Fatalf("message = %q", check.Message)
		}
		if gotHost != "files.example" || gotPort != 22 {
			t.Fatalf("probed %s:%d", gotHost, gotPort)
		}
	})
	t.Run("path destination is skipped", func(t *testing.T) {
		c := Checks{ProbeTCP: func(string, int, time.Duration) error { return errors.New("should not be called") }}
		d := Destination{Name: "Share", Type: DestinationPath, Path: "/mnt/scans/{date}"}
		check := c.CheckDestination(d)
		if check.Severity != SeverityOK {
			t.Fatalf("severity = %v", check.Severity)
		}
	})
	t.Run("paperless port from base_url", func(t *testing.T) {
		var gotPort int
		c := Checks{ProbeTCP: func(host string, port int, timeout time.Duration) error {
			gotPort = port
			return nil
		}}
		d := Destination{Name: "Paperless", Type: DestinationPaperless, BaseURL: "https://paperless.example:8443"}
		c.CheckDestination(d)
		if gotPort != 8443 {
			t.Fatalf("port = %d", gotPort)
		}
	})
	t.Run("paperless default ports", func(t *testing.T) {
		c := Checks{ProbeTCP: func(host string, port int, timeout time.Duration) error {
			if host != "paperless.example" {
				t.Errorf("host = %q", host)
			}
			if port != 443 {
				t.Errorf("port = %d", port)
			}
			return nil
		}}
		d := Destination{Name: "Paperless", Type: DestinationPaperless, BaseURL: "https://paperless.example"}
		c.CheckDestination(d)
	})
	t.Run("paperless http default port 80", func(t *testing.T) {
		var gotPort int
		c := Checks{ProbeTCP: func(host string, port int, timeout time.Duration) error {
			gotPort = port
			return nil
		}}
		d := Destination{Name: "Paperless", Type: DestinationPaperless, BaseURL: "http://paperless.example"}
		c.CheckDestination(d)
		if gotPort != 80 {
			t.Fatalf("port = %d", gotPort)
		}
	})
}

func TestPaperlessTLSWarning(t *testing.T) {
	cfg := &Config{
		Display:  Display{},
		Scanner:  Scanner{},
		Pipeline: Pipeline{},
		Profiles: nil,
		Spool:    Spool{},
		UI:       UI{},
		State:    State{},
		Destinations: []Destination{
			{Name: "Paperless", Type: DestinationPaperless, BaseURL: "https://paperless.example", TLSInsecure: true},
			{Name: "Archive", Type: DestinationSFTP, Host: "files.example", User: "scans", Path: "/incoming/{date}"},
		},
	}
	c := fakeChecks()
	warnings := c.CheckPaperlessTLS(cfg.Destinations)
	if len(warnings) != 1 {
		t.Fatalf("warnings = %d", len(warnings))
	}
	if warnings[0].Name != "paperless_tls:Paperless" {
		t.Fatalf("warning name = %q", warnings[0].Name)
	}
	if warnings[0].Severity != SeverityWarning {
		t.Fatalf("severity = %v", warnings[0].Severity)
	}
}

func TestRun(t *testing.T) {
	tmp := t.TempDir()
	cfg := &Config{
		State: State{DB: filepath.Join(tmp, "state.db")},
		Spool: Spool{Dir: tmp},
		Destinations: []Destination{
			{Name: "Share", Type: DestinationPath, Path: "/mnt/scans/{date}"},
		},
	}
	c := fakeChecks()
	checks := c.Run(cfg)
	if len(FatalChecks(checks)) != 0 {
		t.Fatalf("unexpected fatal checks: %v", FatalChecks(checks))
	}
	if len(DegradedChecks(checks)) != 0 {
		t.Fatalf("unexpected degraded checks: %v", DegradedChecks(checks))
	}
	var names []string
	for _, chk := range checks {
		names = append(names, chk.Name)
	}
	foundState, foundSpool := false, false
	for _, name := range names {
		if name == "state_dir" {
			foundState = true
		}
		if name == "spool_dir" {
			foundSpool = true
		}
	}
	if !foundState || !foundSpool {
		t.Fatalf("missing checks; names = %v", names)
	}
}

func TestHasWarnings(t *testing.T) {
	if HasWarnings([]Check{{Name: "x", Severity: SeverityOK}}) {
		t.Error("no warnings expected")
	}
	if !HasWarnings([]Check{{Name: "x", Severity: SeverityWarning}}) {
		t.Error("expected warning")
	}
}

func TestFatalChecksFilter(t *testing.T) {
	checks := []Check{
		{Name: "a", Severity: SeverityOK},
		{Name: "b", Severity: SeverityFatal},
		{Name: "c", Severity: SeverityDegraded},
		{Name: "d", Severity: SeverityWarning},
	}
	if got := FatalChecks(checks); len(got) != 1 || got[0].Name != "b" {
		t.Fatalf("fatal = %v", got)
	}
	if got := DegradedChecks(checks); len(got) != 1 || got[0].Name != "c" {
		t.Fatalf("degraded = %v", got)
	}
	if got := WarningChecks(checks); len(got) != 1 || got[0].Name != "d" {
		t.Fatalf("warning = %v", got)
	}
}
