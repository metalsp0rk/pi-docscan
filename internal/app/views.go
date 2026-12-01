package app

import (
	"context"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/config"
)

// Read-only detail views the panel renders on Ready and in Settings. They
// project the controller's config copies and the queue onto the small shapes
// the screens draw; the panel never reads internal/config or the store
// directly.

// ProfileDetail is one profile as the Settings screen shows and edits it.
type ProfileDetail struct {
	Name       string
	PageSize   string
	Mode       string
	Resolution int
	Deskew     bool
	Sharpen    bool
	Text       TriState // text recognition: on/off/unavailable
}

// ProfileResolutions, ProfilePageSizes, and ProfileModes are the short lists
// Settings offers (spec § Settings: named page size, mode, resolution from
// short lists — never a free numeric field). A profile's current value is
// always displayed even when the operator configured something else.
var (
	ProfileResolutions = []int{200, 300, 600}
	ProfilePageSizes   = []string{"letter", "legal", "a4", "a5", "receipt", "id", "photo", "auto"}
	ProfileModes       = []string{"color", "gray", "lineart"}
)

// ProfileDetails returns every profile in config order for Settings. The
// text mark follows the same auto rule as the Ready screen marks: resolved
// against the currently selected destination.
func (c *Controller) ProfileDetails() []ProfileDetail {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]ProfileDetail, 0, len(c.profs))
	for _, name := range c.profs {
		p := c.prof[name]
		d := ProfileDetail{
			Name:       name,
			PageSize:   p.PageSize,
			Mode:       p.Mode,
			Resolution: p.Resolution,
			Deskew:     c.flagOr(p.Deskew, c.cfg.Pipeline.Deskew),
			Sharpen:    c.flagOr(p.Sharpen, c.cfg.Pipeline.Sharpen),
		}
		if !c.ocrAvailable() {
			d.Text = StageUnavailable
		} else {
			switch c.modeOr(p.OCR, c.cfg.Pipeline.OCR) {
			case config.OCROn:
				d.Text = StageOn
			case config.OCROff:
				d.Text = StageOff
			default: // auto
				d.Text = tri(c.autoOCR())
			}
		}
		out = append(out, d)
	}
	return out
}

// DestinationDetail is one configured destination: its name, type, and
// whether Settings offers a host test (paperless and SFTP — a path has no
// host to answer, spec § Settings).
type DestinationDetail struct {
	Name      string
	Type      string // "paperless" | "sftp" | "path"
	Testable  bool
	IsCurrent bool
	IsDefault bool
}

// DestinationDetails lists destinations in config order.
func (c *Controller) DestinationDetails() []DestinationDetail {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]DestinationDetail, 0, len(c.cfg.Destinations))
	for _, d := range c.cfg.Destinations {
		out = append(out, DestinationDetail{
			Name:      d.Name,
			Type:      string(d.Type),
			Testable:  d.Type != config.DestinationPath,
			IsCurrent: d.Name == c.destName,
			IsDefault: d.Name == c.cfg.UI.DefaultDestination,
		})
	}
	return out
}

// ScannerDetail is the Settings scanner line.
type ScannerDetail struct {
	Available bool
	Name      string
	Reason    string
}

// Scanner returns the discovered-scanner detail for Settings.
func (c *Controller) Scanner() ScannerDetail {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ScannerDetail{Available: c.scanner.Available, Name: c.scanner.Name, Reason: c.scanner.Reason}
}

// QueueRow is one waiting job in the queue list (read-only; actions are
// RetryJob and DiscardQueueJob).
type QueueRow struct {
	ID          string
	Profile     string
	Destination string
	Pages       int
	Attempts    int
	WaitingFor  time.Duration // remaining backoff, 0 when due now
	DueNow      bool
}

// Queue lists the jobs waiting to send, oldest first (spec § Settings: show
// the queue and retry or discard a job).
func (c *Controller) Queue(ctx context.Context) ([]QueueRow, error) {
	js, err := c.deps.Store.QueuedJobs(ctx)
	if err != nil {
		return nil, err
	}
	now := c.now()
	out := make([]QueueRow, 0, len(js))
	for _, j := range js {
		r := QueueRow{
			ID:          j.ID,
			Profile:     j.Profile,
			Destination: j.DestinationName,
			Pages:       j.PageCount,
			Attempts:    j.Attempts,
			DueNow:      true,
		}
		if j.NextAttemptAt != nil {
			if d := j.NextAttemptAt.Sub(now); d > 0 {
				r.WaitingFor, r.DueNow = d, false
			}
		}
		out = append(out, r)
	}
	return out, nil
}
