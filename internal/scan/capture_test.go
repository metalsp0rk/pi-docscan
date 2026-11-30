package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeRunner is the injectable seam for the matrix; it never touches the
// real scanimage binary.
type fakeRunner struct {
	caps    *Capabilities
	callLog [][]string
	respond func(ctx context.Context, args []string, dir string, onProgress func()) error
}

func (f *fakeRunner) LookPath() error { return nil }

func (f *fakeRunner) ListDevices() ([]Device, error) {
	return []Device{{Name: f.caps.Device}}, nil
}

func (f *fakeRunner) Capabilities(device string) (*Capabilities, error) {
	c := *f.caps
	c.Device = device
	return &c, nil
}

func (f *fakeRunner) RunScan(ctx context.Context, cmd []string, dir string, timeout time.Duration, onProgress func()) error {
	f.callLog = append(f.callLog, append([]string(nil), cmd...))
	if f.respond == nil {
		return nil
	}
	return f.respond(ctx, cmd, dir, onProgress)
}

// batchRespond writes one file per content into dir (batch mode).
func batchRespond(contents []string) func(ctx context.Context, args []string, dir string, onProgress func()) error {
	return func(ctx context.Context, args []string, dir string, onProgress func()) error {
		for i, content := range contents {
			name := fmt.Sprintf("%03d.png", i+1)
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
				return err
			}
			if onProgress != nil {
				onProgress()
			}
		}
		return nil
	}
}

// oneShotRespond writes successive one-shot pages to the --output-file path.
func oneShotRespond(contents []string) func(ctx context.Context, args []string, dir string, onProgress func()) error {
	idx := 0
	return func(ctx context.Context, args []string, dir string, onProgress func()) error {
		path := ""
		for _, a := range args {
			if strings.HasPrefix(a, "--output-file=") {
				path = strings.TrimPrefix(a, "--output-file=")
			}
		}
		if path == "" {
			return fmt.Errorf("fake: missing --output-file")
		}
		if idx >= len(contents) {
			return fmt.Errorf("fake: no more one-shot pages")
		}
		content := contents[idx]
		idx++
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return err
		}
		if onProgress != nil {
			onProgress()
		}
		return nil
	}
}

// scriptedPrompt returns a PromptHandler that plays predetermined actions,
// one per PromptKind, repeating the last action once the script runs out.
func scriptedPrompt(script map[PromptKind][]PromptAction) PromptHandler {
	counts := map[PromptKind]int{}
	return func(ctx context.Context, kind PromptKind) (PromptAction, error) {
		acts := script[kind]
		if len(acts) == 0 {
			return Proceed, nil
		}
		i := counts[kind]
		counts[kind]++
		if i >= len(acts) {
			i = len(acts) - 1
		}
		return acts[i], nil
	}
}

// capsFeederBothSides: flatbed + feeder, no duplex.
func capsFeederBothSides() *Capabilities {
	return &Capabilities{
		Device:         "TESTSCANNER",
		Sources:        []string{"Flatbed", "ADF"},
		Modes:          []string{"Color", "Gray"},
		Resolutions:    []int{75, 150, 300},
		Unit:           "mm",
		Feeder:         true,
		FeederSource:   "ADF",
		Duplex:         false,
		PageSizeValues: []string{"letter", "a4"},
		BedWidth:       215.9,
		BedHeight:      279.4,
		BedUnit:        "mm",
	}
}

// capsFlatbedOnly: no feeder, no duplex.
func capsFlatbedOnly() *Capabilities {
	return &Capabilities{
		Device:      "FLATBED",
		Sources:     []string{"Default"},
		Modes:       []string{"Color", "Gray"},
		Resolutions: []int{300},
		Unit:        "mm",
		Feeder:      false,
		Duplex:      false,
		BedWidth:    215.9,
		BedHeight:   279.4,
		BedUnit:     "mm",
	}
}

// capsDuplex: hardware duplex + feeder.
func capsDuplex() *Capabilities {
	return &Capabilities{
		Device:       "DUPLX",
		Sources:      []string{"ADF", "ADF Duplex"},
		Modes:        []string{"Color", "Gray"},
		Resolutions:  []int{300},
		Unit:         "mm",
		Feeder:       true,
		FeederSource: "ADF",
		Duplex:       true,
		DuplexSource: "ADF Duplex",
		BedWidth:     215.9,
		BedHeight:    279.4,
		BedUnit:      "mm",
	}
}

// newCapture builds a Capture with the fake runner and a temp spool dir.
func newCapture(t *testing.T, caps *Capabilities, respond func(ctx context.Context, args []string, dir string, onProgress func()) error) (*Capture, *fakeRunner) {
	t.Helper()
	f := &fakeRunner{caps: caps, respond: respond}
	return &Capture{Runner: f, SpoolDir: t.TempDir()}, f
}

// readPages reads every page in the result and returns raw contents.
func readPages(t *testing.T, r *Result) []string {
	t.Helper()
	out := make([]string, 0, len(r.Pages))
	for _, p := range r.Pages {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read page %s: %v", p, err)
		}
		out = append(out, string(data))
	}
	return out
}

func baseOf(t *testing.T, r *Result) []string {
	t.Helper()
	out := make([]string, 0, len(r.Pages))
	for _, p := range r.Pages {
		out = append(out, filepath.Base(p))
	}
	return out
}
