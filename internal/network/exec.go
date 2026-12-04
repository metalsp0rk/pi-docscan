package network

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// DefaultTimeout bounds one production nmcli call. nmcli answers in
// milliseconds; the timeout exists for the wedged-D-Bus case, so a
// stuck NetworkManager surfaces as nm_failed with a deadline instead
// of hanging the panel forever.
const DefaultTimeout = 10 * time.Second

// Options controls how the Client finds and runs nmcli, mirroring the
// LookPath/Run seam of internal/ocr (spec § Decisions: shell-out, never
// link). Production wiring comes from NewExecOptions; tests substitute
// both fields. Every field may be left zero for NewClient, which fills
// production defaults.
type Options struct {
	// Sudo routes every command through "sudo -n" — the appliance
	// path enforced by /etc/sudoers.d/docscan. Development machines
	// that can talk to NM directly leave it false.
	Sudo bool

	// LookPath probes the exact binaries we are about to exec: the
	// pinned /usr/bin/nmcli, plus sudo when Sudo is set.
	LookPath func() (nmcli string, sudo string, err error)

	// Run executes an argv slice exactly as argv.go built it and
	// returns both captured streams. Non-nil errors are mapped to the
	// taxonomy by classifyRun, never shown raw.
	Run func(ctx context.Context, argv []string) (stdout string, stderr string, err error)

	// Timeout bounds the production Run. Zero becomes DefaultTimeout.
	// (The production Run returned by NewExecOptions reads the
	// Timeout bound into it at construction; tests rebind it via the
	// unexported method value to exercise short deadlines.)
	Timeout time.Duration
}

// lookPath is exec.LookPath behind a seam so availability branches are
// deterministic without a real nmcli on disk.
var lookPath = exec.LookPath

// NewExecOptions returns production Options: LookPath probes the pinned
// nmcli (and sudo when sudo is true) and Run execs the built argv
// directly. Like ocr.NewExecOptions it downloads and links nothing —
// the operator installs the packages (contracts § Package pins).
func NewExecOptions(sudo bool) Options {
	o := Options{Sudo: sudo, Timeout: DefaultTimeout}
	o.LookPath = o.probeLookPath
	o.Run = o.runProduction
	return o
}

// probeLookPath checks the binaries baseArgs actually emits: /usr/bin/
// nmcli by pinned path (exec.LookPath takes a path containing a
// separator literally — the same resolution sudo performs), and sudo by
// name, like the wiring.go restarts do.
func (o Options) probeLookPath() (string, string, error) {
	nm, err := lookPath(nmcliPath)
	if err != nil {
		return "", "", err
	}
	if !o.Sudo {
		return nm, "", nil
	}
	su, err := lookPath(sudoBinary)
	if err != nil {
		return "", "", err
	}
	return nm, su, nil
}

// runProduction execs argv — verbatim from argv.go, never re-parsed —
// under the options timeout. A deadline is surfaced as
// context.DeadlineExceeded wrapping the exec error, so the log says
// "wedged", distinct from "refused" or "missing".
func (o Options) runProduction(ctx context.Context, argv []string) (string, string, error) {
	if len(argv) == 0 {
		return "", "", errors.New("network: refusing to run an empty argv")
	}
	d := o.Timeout
	if d <= 0 {
		d = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	var stdout, stderr strings.Builder
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil && ctx.Err() != nil {
		return stdout.String(), stderr.String(), fmt.Errorf("%w: %v", ctx.Err(), err)
	}
	return stdout.String(), stderr.String(), err
}
