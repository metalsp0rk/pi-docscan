package ocr

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// NewExecOptions builds production Options that shell out to the `tesseract`
// on PATH. It never links libtesseract (spec § Decisions → Local OCR) and
// never downloads language packs — the operator installs those. The caller
// must still set Mode/DestType (and optionally Language/Logger) — the
// pipeline derives them from the profile and destination.
func NewExecOptions(tempDir string) Options {
	return Options{
		TempDir: tempDir,
		LookPath: func() (string, error) {
			return exec.LookPath("tesseract")
		},
		Run: func(ctx context.Context, args ...string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, TesseractTimeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, "tesseract", args...)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				return out, fmt.Errorf("tesseract %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
			}
			return out, nil
		},
	}
}
