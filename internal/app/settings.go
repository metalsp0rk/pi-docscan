package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/metalsp0rk/pi-docscan/internal/config"
)

// Settings is the gear on Ready, not a fifth scan-path mode (spec § The
// panel → Settings). Edits to YAML-defined choices are runtime state for
// the session (persisted deliberately via UpdateProfile); profile
// creation and deletion live in profiles.go and never touch the YAML
// file. Destinations and passwords stay YAML and are never created here.

// OpenSettings shows the gear screen. Scanning from Settings is refused
// (PressScan requires Ready), so no keyboard or list can leak onto the
// scan path.
func (c *Controller) OpenSettings() {
	c.mu.Lock()
	c.settingsOpen = true
	c.mu.Unlock()
	c.notify()
}

// CloseSettings returns to Ready.
func (c *Controller) CloseSettings() {
	c.mu.Lock()
	c.settingsOpen = false
	c.mu.Unlock()
	c.notify()
}

// SetDefaultDestination changes the session default (and the current
// selection when the scan path is idle).
func (c *Controller) SetDefaultDestination(name string) error {
	c.mu.Lock()
	if !contains(c.dests, name) {
		c.mu.Unlock()
		return fmt.Errorf("app: unknown destination %q", name)
	}
	c.cfg.UI.DefaultDestination = name
	c.destName = name
	c.mu.Unlock()
	c.notify()
	return nil
}

// SetDefaultProfile changes the session default profile.
func (c *Controller) SetDefaultProfile(idOrName string) error {
	c.mu.Lock()
	id, ok := c.resolveProfile(idOrName)
	if !ok {
		c.mu.Unlock()
		return fmt.Errorf("app: unknown profile %q", idOrName)
	}
	c.cfg.UI.DefaultProfile = c.labels[id]
	c.profID = id
	c.mu.Unlock()
	c.notify()
	return nil
}

// Stage names for ToggleProfileStage (spec § Settings: deskew, sharpen,
// text recognition — never a free numeric field).
const (
	StageDeskew  = "deskew"
	StageSharpen = "sharpen"
	StageText    = "text"
)

// ToggleProfileStage turns one processing stage on or off for an existing
// profile (runtime, this session; YAML stays the permanent record).
func (c *Controller) ToggleProfileStage(idOrProfile, stage string, on bool) error {
	c.mu.Lock()
	id, ok := c.resolveProfile(idOrProfile)
	if !ok {
		c.mu.Unlock()
		return fmt.Errorf("app: unknown profile %q", idOrProfile)
	}
	p := c.prof[id]
	switch stage {
	case StageDeskew:
		v := on
		p.Deskew = &v
	case StageSharpen:
		v := on
		p.Sharpen = &v
	case StageText:
		m := config.OCROn
		if !on {
			m = config.OCROff
		}
		p.OCR = &m
	default:
		c.mu.Unlock()
		return fmt.Errorf("app: unknown stage %q", stage)
	}
	c.persistIfPanel(id)
	c.mu.Unlock()
	c.notify()
	return nil
}

// SetProfileOCRMode sets the text-recognition mode ("auto", "on", "off")
// on a profile — the options sub-menu of the Pipeline tab (issue #58).
// The stage TOGGLE stays on/off semantics; this is the honest option it
// hides behind, now reachable.
func (c *Controller) SetProfileOCRMode(idOrProfile, mode string) error {
	switch config.OCRMode(mode) {
	case config.OCRAuto, config.OCROn, config.OCROff:
	default:
		return fmt.Errorf("app: unknown ocr mode %q", mode)
	}
	c.mu.Lock()
	id, ok := c.resolveProfile(idOrProfile)
	if !ok {
		c.mu.Unlock()
		return fmt.Errorf("app: unknown profile %q", idOrProfile)
	}
	m := config.OCRMode(mode)
	c.prof[id].OCR = &m
	c.persistIfPanel(id)
	c.mu.Unlock()
	c.notify()
	return nil
}

// SetProfileSize picks a named page size for an existing profile; mode
// and resolution come from the Capture dropdowns — never free numeric
// entry (spec § Settings). The accepted set is the short list UNION
// what the connected device actually offers (issue #68): a scanner
// that advertises 120 dpi or A5 via scanimage -A can be set to it,
// while values the panel has no geometry or words for stay refused.
func (c *Controller) SetProfileSize(idOrProfile, pageSize, mode string, resolution int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.resolveProfile(idOrProfile)
	if !ok {
		return fmt.Errorf("app: unknown profile %q", idOrProfile)
	}
	p := c.prof[id]
	ch := c.profileFieldOptionsLocked(p)
	if !contains(ch.Sizes, pageSize) {
		return fmt.Errorf("app: unknown page size %q", pageSize)
	}
	if !contains(ch.Modes, mode) {
		return fmt.Errorf("app: unknown mode %q", mode)
	}
	if !containsInt(ch.Resolutions, resolution) {
		return fmt.Errorf("app: resolution %d is not on this scanner", resolution)
	}
	p.PageSize, p.Mode, p.Resolution = pageSize, mode, resolution
	c.persistIfPanel(id)
	c.notify()
	return nil
}

// RescanScanner re-probes devices when a Discover function is wired
// (Settings "show the discovered scanner, and rescan").
func (c *Controller) RescanScanner(ctx context.Context) error {
	if c.deps.Discover == nil {
		return errors.New("app: scanner discovery is not wired")
	}
	c.SetScanner(c.deps.Discover(ctx))
	return nil
}

// TestDestination answers "does the host respond" for one configured
// destination (required for paperless/SFTP per spec § Settings).
func (c *Controller) TestDestination(ctx context.Context, name string) error {
	if c.deps.TestDest == nil {
		return errors.New("app: destination test is not wired")
	}
	c.mu.Lock()
	var found *config.Destination
	for i := range c.cfg.Destinations {
		if c.cfg.Destinations[i].Name == name {
			found = &c.cfg.Destinations[i]
		}
	}
	c.mu.Unlock()
	if found == nil {
		return fmt.Errorf("app: unknown destination %q", name)
	}
	return c.deps.TestDest(ctx, *found)
}

// PipelineParams is the Pipeline tab's knob read (issue #60), zeroed
// to honest defaults when YAML never set them.
func (c *Controller) PipelineParams() (deskewRange float64, sharpenStrength string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	deskewRange = c.cfg.Pipeline.DeskewAngleRange
	if deskewRange <= 0 {
		deskewRange = 10
	}
	sharpenStrength = c.cfg.Pipeline.SharpenStrength
	if sharpenStrength == "" {
		sharpenStrength = "default"
	}
	return deskewRange, sharpenStrength
}

// SetDeskewRange moves the deskew ± search range (issue #60). Only the
// offered set is accepted — the same list the panel shows. The change
// is runtime state: it applies to the next scan and resets to YAML on
// restart (the panel never writes YAML).
func (c *Controller) SetDeskewRange(v float64) error {
	ok := false
	for _, a := range config.DeskewRanges {
		if a == v {
			ok = true
		}
	}
	if !ok {
		return fmt.Errorf("app: deskew range must be one of 2, 5, 10, 15; got %v", v)
	}
	c.mu.Lock()
	c.cfg.Pipeline.DeskewAngleRange = v
	c.mu.Unlock()
	c.notify()
	return nil
}

// SetSharpenStrength sets the unsharp strength word ("gentle",
// "default", "strong"). Runtime-only, like SetDeskewRange.
func (c *Controller) SetSharpenStrength(s string) error {
	ok := false
	for _, w := range config.SharpenStrengths {
		if w == s {
			ok = true
		}
	}
	if !ok {
		return fmt.Errorf("app: sharpen strength must be gentle, default, or strong; got %q", s)
	}
	c.mu.Lock()
	c.cfg.Pipeline.SharpenStrength = s
	c.mu.Unlock()
	c.notify()
	return nil
}

// SetProfileSource pins or clears a profile's scan source (issue #75).
// "" / "auto" clear the pin (the intent matrix decides again). A real
// pin is accepted only when the CONNECTED device reports that source —
// matched case-insensitively, stored in the device's own spelling —
// because a pin to a source the glass does not have would either fail
// at capture or, worse, silently scan the wrong one. Without reported
// sources the pin is refused: unknown is not "anything goes".
func (c *Controller) SetProfileSource(idOrProfile, source string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.resolveProfile(idOrProfile)
	if !ok {
		return fmt.Errorf("app: unknown profile %q", idOrProfile)
	}
	p := c.prof[id]
	src := strings.TrimSpace(source)
	if src == "" || strings.EqualFold(src, "auto") {
		p.Source = nil
		c.persistIfPanel(id)
		c.notify()
		return nil
	}
	caps, have := c.scannerCapsLocked()
	if !have || len(caps.Sources) == 0 {
		return fmt.Errorf("app: the scanner does not report its sources")
	}
	for _, s := range caps.Sources {
		if strings.EqualFold(strings.TrimSpace(s), src) {
			v := s // device spelling
			p.Source = &v
			c.persistIfPanel(id)
			c.notify()
			return nil
		}
	}
	return fmt.Errorf("app: scanner has no source %q", src)
}
