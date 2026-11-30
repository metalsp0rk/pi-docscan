package ocr

import (
	"strings"
)

// ResolveMode returns the effective mode for a destination. A profile's
// forced on/off wins over the pipeline's auto.
//
// auto means: off for paperless-ngx destinations (it re-reads on ingest);
// on for file/SFTP destinations only when tesseract is installed; otherwise
// off (Apply surfaces this as "tesseract not installed").
func ResolveMode(mode Mode, destType string, tesseractAvailable bool) Mode {
	switch mode {
	case ModeOff:
		return ModeOff
	case ModeOn:
		return ModeOn
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(destType)), "paperless") {
		return ModeOff
	}
	if !tesseractAvailable {
		return ModeOff
	}
	return ModeOn
}
