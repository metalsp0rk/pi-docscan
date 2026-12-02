package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/config"
)

// Read-only detail views the panel renders on Ready and in Settings. They
// project the controller's config copies and the queue onto the small shapes
// the screens draw; the panel never reads internal/config or the store
// directly.

// ProfileDetail is one profile as the Settings screen shows and edits it.
type ProfileDetail struct {
	ID         string // stable key (issue #58)
	Name       string // display name
	OCRMode    string // resolved: "auto" | "on" | "off" (Pipeline submenu)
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
// The size order is the Ready screen's too: common sizes first.
var (
	ProfileResolutions = []int{200, 300, 600}
	ProfilePageSizes   = []string{"letter", "a4", "legal", "card", "a5", "receipt", "photo", "auto"}
	ProfileModes       = []string{"color", "gray", "lineart"}
)

// PageSizeOption is one page-size chip on the Ready screen (spec § The
// panel → Ready: the kiosk knob is the size of the thing you put on the
// glass; the profile behind it carries mode and resolution).
type PageSizeOption struct {
	Label    string // panel words: "Letter", "Business card"
	Size     string // config size key: "letter", "card"
	Profile  string // profile ID: selecting this chip activates that profile
	Selected bool   // this chip is the current selection's size
}

// sizeLabels are the panel words per size key; anything unlisted capitalizes
// its first letter (an operator-defined custom falls through honestly).
var sizeLabels = map[string]string{
	"letter":  "Letter",
	"a4":      "A4",
	"legal":   "Legal",
	"card":    "Business card",
	"a5":      "A5",
	"receipt": "Receipt",
	"photo":   "Photo",
	"auto":    "Full bed",
}

// PageSizeLabel is the panel word for a config size key ("letter" →
// "Letter", "card" → "Business card"). The Ready chips and the Settings
// short lists show words, never keys (design standards: speak the
// person's words).
func PageSizeLabel(size string) string { return sizeLabel(size) }

// ModeLabel is the panel word for a mode key ("color" → "Color").
func ModeLabel(mode string) string {
	if mode == "" {
		return mode
	}
	r := []rune(mode)
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

func sizeLabel(size string) string {
	if l, ok := sizeLabels[size]; ok {
		return l
	}
	if size == "" {
		return "Full bed"
	}
	r := []rune(size)
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

// PageSizes lists the distinct page sizes of the configured profiles for
// the Ready chips: common sizes first (the order of ProfilePageSizes),
// anything custom after in config order. A size maps to the FIRST profile
// configured with it; Settings remains where profiles themselves live.
func (c *Controller) PageSizes() []PageSizeOption {
	c.mu.Lock()
	defer c.mu.Unlock()
	bySize := map[string]PageSizeOption{}
	var rest []PageSizeOption
	for _, id := range c.profs {
		size := strings.ToLower(strings.TrimSpace(c.prof[id].PageSize))
		if size == "" {
			size = "auto"
		}
		if _, dup := bySize[size]; dup {
			continue
		}
		opt := PageSizeOption{Label: sizeLabel(size), Size: size, Profile: id}
		bySize[size] = opt
		if !contains(ProfilePageSizes, size) {
			rest = append(rest, opt)
		}
	}
	out := make([]PageSizeOption, 0, len(bySize))
	for _, size := range ProfilePageSizes {
		if opt, ok := bySize[size]; ok {
			out = append(out, opt)
		}
	}
	out = append(out, rest...)
	for i := range out {
		out[i].Selected = out[i].Profile == c.profID
	}
	return out
}

// SelectPageSize picks the first profile configured with the given size
// (Ready chip tap). Unknown sizes are refused, never guessed.
func (c *Controller) SelectPageSize(size string) error {
	size = strings.ToLower(strings.TrimSpace(size))
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range c.profs {
		if strings.ToLower(strings.TrimSpace(c.prof[id].PageSize)) == size {
			c.profID = id
			c.notify()
			return nil
		}
	}
	return fmt.Errorf("app: no profile for page size %q", size)
}

// ProfileDetails returns every profile in config order for Settings. The
// text mark follows the same auto rule as the Ready screen marks: resolved
// against the currently selected destination.
func (c *Controller) ProfileDetails() []ProfileDetail {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]ProfileDetail, 0, len(c.profs))
	for _, id := range c.profs {
		p := c.prof[id]
		d := ProfileDetail{
			ID:         id,
			Name:       c.labels[id],
			PageSize:   p.PageSize,
			Mode:       p.Mode,
			Resolution: p.Resolution,
			Deskew:     c.flagOr(p.Deskew, c.cfg.Pipeline.Deskew),
			Sharpen:    c.flagOr(p.Sharpen, c.cfg.Pipeline.Sharpen),
		}
		mode := c.modeOr(p.OCR, c.cfg.Pipeline.OCR)
		d.OCRMode = string(mode)
		if !c.ocrAvailable() {
			d.Text = StageUnavailable
		} else {
			switch mode {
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
