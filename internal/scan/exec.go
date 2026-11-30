package scan

import (
	"fmt"
	"os/exec"
	"strings"
)

// Exec is the production Probing implementation: it shells out to the
// real scanimage binary. Capture is not in scope here — this is discovery
// only (spec § Scanner → Discovery).
type Exec struct{}

// LookPath verifies that scanimage is available on PATH.
func (Exec) LookPath() error {
	_, err := exec.LookPath("scanimage")
	return err
}

// ListDevices runs scanimage -L and parses the result.
func (Exec) ListDevices() ([]Device, error) {
	out, err := runScanimage("-L")
	if err != nil {
		return nil, fmt.Errorf("scanimage -L: %w", err)
	}
	return ParseDevices(out)
}

// Capabilities runs scanimage -A -d <device> and parses the result.
func (Exec) Capabilities(device string) (*Capabilities, error) {
	out, err := runScanimage("-A", "-d", device)
	if err != nil {
		return nil, fmt.Errorf("scanimage -A %s: %w", device, err)
	}
	return ParseCapabilities(out)
}

func runScanimage(args ...string) (string, error) {
	cmd := exec.Command("scanimage", args...)
	// Let stderr flow through to the caller's logs via the error's message.
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("scanimage %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
