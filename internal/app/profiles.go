package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	mrand "math/rand"
	"strings"

	"github.com/google/uuid"

	"github.com/metalsp0rk/pi-docscan/internal/config"
	"github.com/metalsp0rk/pi-docscan/internal/jobs"
)

// Panel-managed profiles (issue #58). Profiles are keyed by UUID; the
// name is display-only. The YAML list stays the baseline; the panel
// layers records over it in SQLite:
//
//	New     creates a "panel" profile (a copy of the active settings)
//	Update  writes/refreshes a "present" record for the selected profile
//	Apply   activates the listed selection
//	Delete  removes a panel record or writes a "deleted" tombstone for a
//	        YAML profile so it stays hidden even after config edits
//
// Edits to a YAML profile (toggles, size/mode/resolution) are session
// state until Update writes them — Update is the deliberate act.

// ProfileStore persists panel-managed profiles. *jobs.Store implements it.
type ProfileStore interface {
	PutProfile(ctx context.Context, rec jobs.ProfileRecord) error
	DeleteProfileRecord(ctx context.Context, id string) error
	ProfileRecords(ctx context.Context) ([]jobs.ProfileRecord, error)
}

// ProfileOption is one row of the Profiles tab list.
type ProfileOption struct {
	ID       string
	Label    string
	Active   bool // the profile Ready is scanning with
	FromYAML bool
}

// ProfileOptions lists profiles in display order (YAML order, then panel
// profiles by creation time).
func (c *Controller) ProfileOptions() []ProfileOption {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]ProfileOption, 0, len(c.profs))
	for _, id := range c.profs {
		out = append(out, ProfileOption{
			ID:       id,
			Label:    c.labels[id],
			Active:   id == c.profID,
			FromYAML: c.origin[id] != jobs.PanelSource,
		})
	}
	return out
}

// profileLabels maps IDs to display names (Snapshot.Profiles).
func (c *Controller) profileLabels() []string {
	out := make([]string, 0, len(c.profs))
	for _, id := range c.profs {
		out = append(out, c.labels[id])
	}
	return out
}

// resolveProfile maps an ID or display name to a profile ID (must hold c.mu).
func (c *Controller) resolveProfile(idOrName string) (string, bool) {
	if _, ok := c.prof[idOrName]; ok {
		return idOrName, true
	}
	for _, id := range c.profs {
		if c.labels[id] == idOrName {
			return id, true
		}
	}
	return "", false
}

// applyStoredProfiles layers stored records over the YAML list (run from
// New; must hold no lock yet since the controller is not shared).
func (c *Controller) applyStoredProfiles(ctx context.Context) error {
	if c.deps.Profiles == nil {
		return nil
	}
	recs, err := c.deps.Profiles.ProfileRecords(ctx)
	if err != nil {
		return fmt.Errorf("app: load stored profiles: %w", err)
	}
	for _, rec := range recs {
		switch rec.State {
		case jobs.ProfileDeleted:
			name := yamlName(rec.Source)
			for i, id := range c.profs {
				if c.labels[id] == name && c.origin[id] != jobs.PanelSource {
					c.removeProfileAt(i)
					break
				}
			}
		case jobs.ProfilePresent:
			p, err := decodeProfile(rec)
			if err != nil {
				return err
			}
			if rec.Source == jobs.PanelSource {
				// Panel profile: append with its stored id.
				if p.ID == "" {
					p.ID = rec.ID
				}
				if c.prof[p.ID] != nil {
					continue // already present (YAML carried the same id)
				}
				c.prof[p.ID] = &p
				c.labels[p.ID] = firstNonEmpty(rec.Name, p.Name)
				c.origin[p.ID] = jobs.PanelSource
				c.profs = append(c.profs, p.ID)
				continue
			}
			// YAML overlay (Update of a YAML profile): match by YAML name
			// and adopt the record's id, which is how the id stays stable
			// across restarts once a profile has been updated.
			name := yamlName(rec.Source)
			for _, id := range c.profs {
				if c.origin[id] == "yaml:"+name {
					p.ID = id
					if p.Name == "" {
						p.Name = c.labels[id]
					}
					c.prof[id] = &p
					c.labels[id] = firstNonEmpty(rec.Name, p.Name)
					c.origin[id] = rec.Source
					break
				}
			}
		}
	}
	if len(c.profs) == 0 {
		return fmt.Errorf("app: stored records deleted every profile")
	}
	if _, ok := c.prof[c.profID]; !ok {
		c.profID = c.profs[0]
	}
	return nil
}

// NewProfile creates a panel profile that copies the ACTIVE profile's
// resolved settings (issue #58: "copies all the configuration"). Until the
// on-screen keyboard (#59) lands, the display name is a 24-character
// random string. Returns the new profile's ID.
func (c *Controller) NewProfile(ctx context.Context) (string, error) {
	c.mu.Lock()
	name := c.uniqueRandomName()
	c.mu.Unlock()
	return c.NewProfileNamed(ctx, name)
}

// NewProfileNamed creates a panel profile carrying the NAME typed on
// the on-screen keyboard (issue #59): trimmed, non-empty, at most 40
// runes (RenameProfile's bound, the same door). Names are display-only
// and may repeat (issue #58): uniqueness is a courtesy, not a rule.
func (c *Controller) NewProfileNamed(ctx context.Context, name string) (string, error) {
	name = trimName(name)
	if name == "" {
		return "", errors.New("app: profile name must not be empty")
	}
	if len([]rune(name)) > 40 {
		return "", errors.New("app: profile name too long (40 runes max)")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	src := c.profile()
	p := c.effectiveCopy(src)
	p.ID = newProfileID()
	p.Name = name
	c.prof[p.ID] = &p
	c.labels[p.ID] = p.Name
	c.origin[p.ID] = jobs.PanelSource
	c.profs = append(c.profs, p.ID)
	if err := c.persistProfile(ctx, p.ID); err != nil {
		c.removeLast()
		return "", err
	}
	c.notify()
	return p.ID, nil
}

// RenameProfile sets a profile's display name (the door the on-screen
// keyboard #59 will walk through). The ID never changes.
func (c *Controller) RenameProfile(ctx context.Context, idOrName, name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.resolveProfile(idOrName)
	if !ok {
		return fmt.Errorf("app: unknown profile %q", idOrName)
	}
	name = trimName(name)
	if name == "" {
		return fmt.Errorf("app: profile name must not be empty")
	}
	if len([]rune(name)) > 40 {
		return fmt.Errorf("app: profile name too long (%d runes, max 40)", len([]rune(name)))
	}
	c.prof[id].Name = name
	c.labels[id] = name
	if c.origin[id] == jobs.PanelSource || c.stored(id) {
		if err := c.persistProfile(ctx, id); err != nil {
			return err
		}
	}
	c.notify()
	return nil
}

// DeleteProfile removes a profile. The last profile cannot be deleted
// (the panel is unusable with none), a panel profile's record is deleted,
// and a YAML profile gets a tombstone that keeps it hidden across
// restarts. Deleting the active profile moves the selection to the first
// remaining one. The UI owns the confirmation dialog.
func (c *Controller) DeleteProfile(ctx context.Context, idOrName string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.resolveProfile(idOrName)
	if !ok {
		return fmt.Errorf("app: unknown profile %q", idOrName)
	}
	if len(c.profs) <= 1 {
		return fmt.Errorf("app: the last profile must stay")
	}
	fromYAML := c.origin[id] != jobs.PanelSource
	label := c.labels[id]
	if c.deps.Profiles != nil {
		if fromYAML {
			rec := jobs.ProfileRecord{ID: id, Source: "yaml:" + label, State: jobs.ProfileDeleted, Name: label, CreatedAt: c.now()}
			if err := c.deps.Profiles.PutProfile(ctx, rec); err != nil {
				return fmt.Errorf("app: tombstone profile: %w", err)
			}
		} else if c.stored(id) {
			if err := c.deps.Profiles.DeleteProfileRecord(ctx, id); err != nil {
				return fmt.Errorf("app: delete stored profile: %w", err)
			}
		}
	}
	idx := -1
	for i, pid := range c.profs {
		if pid == id {
			idx = i
			break
		}
	}
	c.removeProfileAt(idx)
	if c.profID == id {
		c.profID = c.profs[0]
	}
	c.notify()
	return nil
}

// UpdateProfile saves the profile's CURRENT settings (including live
// panel edits) into the store, so they survive restart. For YAML
// profiles this overlays the YAML entry; the YAML file is never written.
func (c *Controller) UpdateProfile(ctx context.Context, idOrName string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.resolveProfile(idOrName)
	if !ok {
		return fmt.Errorf("app: unknown profile %q", idOrName)
	}
	if err := c.persistProfile(ctx, id); err != nil {
		return err
	}
	c.notify()
	return nil
}

// ApplyProfile activates the listed profile (= SelectProfile by ID;
// named for the Profiles tab's Apply button).
func (c *Controller) ApplyProfile(idOrName string) error { return c.SelectProfile(idOrName) }

// ActiveProfileID is the profile Ready scans with.
func (c *Controller) ActiveProfileID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.profID
}

// --- internals (callers hold c.mu unless noted) --------------------------

func (c *Controller) persistProfile(ctx context.Context, id string) error {
	if c.deps.Profiles == nil {
		return nil
	}
	p := c.prof[id]
	doc, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("app: encode profile: %w", err)
	}
	rec := jobs.ProfileRecord{
		ID: id, Source: c.origin[id], State: jobs.ProfilePresent,
		Doc: string(doc), Name: c.labels[id], CreatedAt: c.now(),
	}
	if err := c.deps.Profiles.PutProfile(ctx, rec); err != nil {
		return fmt.Errorf("app: store profile: %w", err)
	}
	return nil
}

// persistIfPanel writes through edits to panel profiles (their YAML
// baseline does not exist; the record IS the profile). Must hold c.mu.
func (c *Controller) persistIfPanel(id string) {
	if c.deps.Profiles == nil || c.origin[id] != jobs.PanelSource {
		return
	}
	if err := c.persistProfile(context.Background(), id); err != nil {
		c.logf("warn", "profile persist: %v", err)
	}
}

func (c *Controller) stored(id string) bool {
	if c.deps.Profiles == nil {
		return false
	}
	recs, err := c.deps.Profiles.ProfileRecords(context.Background())
	if err != nil {
		return false
	}
	for _, r := range recs {
		if r.ID == id {
			return true
		}
	}
	return false
}

func (c *Controller) removeProfileAt(i int) {
	if i < 0 || i >= len(c.profs) {
		return
	}
	id := c.profs[i]
	c.profs = append(c.profs[:i], c.profs[i+1:]...)
	delete(c.prof, id)
	delete(c.labels, id)
	delete(c.origin, id)
}

func (c *Controller) removeLast() { c.removeProfileAt(len(c.profs) - 1) }

// effectiveCopy snapshots the resolved values so the new profile is
// explicit about everything (later YAML default edits must not drift it).
func (c *Controller) effectiveCopy(src *config.Profile) config.Profile {
	ocr := c.modeOr(src.OCR, c.cfg.Pipeline.OCR)
	lang := c.cfg.Pipeline.OCRLanguage
	if src.OCRLanguage != nil {
		lang = *src.OCRLanguage
	}
	d := c.flagOr(src.Deskew, c.cfg.Pipeline.Deskew)
	s := c.flagOr(src.Sharpen, c.cfg.Pipeline.Sharpen)
	b := c.flagOr(src.SkipBlankPages, c.cfg.Pipeline.SkipBlankPages)
	p := config.Profile{
		Name: src.Name, PageSize: src.PageSize, Mode: src.Mode, Resolution: src.Resolution,
		Deskew: &d, Sharpen: &s, OCR: &ocr, SkipBlankPages: &b,
	}
	if lang != "" {
		p.OCRLanguage = &lang
	}
	p.WidthMm, p.HeightMm = src.WidthMm, src.HeightMm
	return p
}

func decodeProfile(rec jobs.ProfileRecord) (config.Profile, error) {
	var p config.Profile
	if err := json.Unmarshal([]byte(rec.Doc), &p); err != nil {
		return config.Profile{}, fmt.Errorf("app: stored profile %s: %w", rec.ID, err)
	}
	return p, nil
}

func yamlName(source string) string {
	if len(source) > 5 && source[:5] == "yaml:" {
		return source[5:]
	}
	return source
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// trimName normalizes a typed name: internal whitespace collapses to
// single spaces, edges removed ("  Weekly  fax " → "Weekly fax").
func trimName(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func newProfileID() string { return uuid.NewString() }

// randomProfileName: 24 chars from a confusable-free alphabet (until #59
// lets people name profiles on the touchscreen).
const nameAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

func randomProfileName() string {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		for i := range buf {
			buf[i] = byte(mrand.Intn(256)) // crypto failure is not fatal for a label
		}
	}
	out := make([]rune, 24)
	for i, b := range buf {
		out[i] = rune(nameAlphabet[int(b)%len(nameAlphabet)])
	}
	return string(out)
}

func (c *Controller) uniqueRandomName() string {
	for attempt := 0; attempt < 32; attempt++ {
		name := randomProfileName()
		taken := false
		for _, id := range c.profs {
			if c.labels[id] == name {
				taken = true
				break
			}
		}
		if !taken {
			return name
		}
	}
	return newProfileID() // never loop forever on a broken RNG
}
