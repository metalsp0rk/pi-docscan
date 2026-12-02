package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/config"
	"github.com/metalsp0rk/pi-docscan/internal/jobs"
)

// Views for issue #52: the Ready page-size chips.

type viewProcessor struct{}

func (viewProcessor) Process(context.Context, ProcessRequest) ([]string, error) {
	return nil, nil
}

type viewDeliverer struct{}

func (viewDeliverer) Send(context.Context, jobs.Job, string, func(string)) error {
	return nil
}

// newViewController builds a controller over an explicit config body —
// the views tests need profiles the shared harness config does not have.
func newViewController(t *testing.T, yamlBody string) *Controller {
	t.Helper()
	dir := t.TempDir()
	spoolDir := filepath.Join(dir, "spool")
	if err := os.MkdirAll(spoolDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	body := yamlBody + `
spool:
  dir: ` + spoolDir + `
ui:
  default_profile: Copy
  default_destination: Share
  return_home_after: 50ms
state:
  db: ` + filepath.Join(dir, "state.db")
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	store, err := jobs.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	c, err := New(cfg, Deps{
		Store: store,
		CaptureFor: func(string, string) Capturer {
			t.Error("capture must not run in a views test")
			return nil
		},
		Processor: viewProcessor{},
		Deliverer: viewDeliverer{},
		Now:       func() time.Time { return time.Now() },
		Log:       func(string, string) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const mixedSizesProfiles = `
scanner:
  device: auto
  timeout: 5s
pipeline:
  deskew: true
  sharpen: false
  ocr: auto
profiles:
  - name: Card
    page_size: card
    mode: color
    resolution: 300
  - name: Receipt
    page_size: receipt
    mode: gray
    resolution: 200
  - name: PhotoLetter
    page_size: a4
    mode: color
    resolution: 300
  - name: Copy
    page_size: letter
    mode: gray
    resolution: 300
  - name: CopyGray
    page_size: letter
    mode: gray
    resolution: 200
destinations:
  - name: Share
    type: path
    path: ` + "/tmp/{name}" + `
`

func TestPageSizesCommonFirstDedupeLabels(t *testing.T) {
	c := newViewController(t, mixedSizesProfiles)
	got := c.PageSizes()
	// Chip.Profile carries the profile ID (issue #58); resolve to labels
	// so the test speaks the person's words.
	label := map[string]string{}
	for _, o := range c.ProfileOptions() {
		label[o.ID] = o.Label
	}
	want := []struct {
		label, profile string
	}{
		{"Letter", "Copy"},        // common order first even though config is Card-first
		{"A4", "PhotoLetter"},     //
		{"Business card", "Card"}, //
		{"Receipt", "Receipt"},    //
	}
	if len(got) != len(want) {
		t.Fatalf("PageSizes = %+v, want %d entries", got, len(want))
	}
	for i, w := range want {
		if got[i].Label != w.label || label[got[i].Profile] != w.profile {
			t.Errorf("chip %d = %s→%s, want %s→%s", i, got[i].Label, label[got[i].Profile], w.label, w.profile)
		}
	}
	// CopyGray (same letter size) is deduped: never a second Letter chip.
	for _, o := range got {
		if label[o.Profile] == "CopyGray" {
			t.Error("second profile on the same size must not duplicate the chip")
		}
	}
	// Exactly the current profile's size carries Selected.
	var sel []string
	for _, o := range got {
		if o.Selected {
			sel = append(sel, label[o.Profile])
		}
	}
	if len(sel) != 1 || sel[0] != "Copy" {
		t.Errorf("Selected chips = %v, want only the current profile Copy", sel)
	}
}

func TestSelectPageSizeMapsToProfile(t *testing.T) {
	c := newViewController(t, mixedSizesProfiles)
	if err := c.SelectPageSize("card"); err != nil {
		t.Fatal(err)
	}
	if s := c.Snapshot(); s.Profile != "Card" {
		t.Errorf("profile = %q, want Card", s.Profile)
	}
	// Case/space tolerant, like every other size entry point.
	if err := c.SelectPageSize(" A4 "); err != nil {
		t.Fatal(err)
	}
	if s := c.Snapshot(); s.Profile != "PhotoLetter" {
		t.Errorf("profile = %q, want PhotoLetter", s.Profile)
	}
	// A size nobody configured is refused by name — never guessed.
	err := c.SelectPageSize("legal")
	if err == nil || !strings.Contains(err.Error(), `legal`) {
		t.Fatalf("err = %v, want a refusal naming the size", err)
	}
	if s := c.Snapshot(); s.Profile != "PhotoLetter" {
		t.Errorf("refused selection changed the profile to %q", s.Profile)
	}
}

func TestSettingsShortListMatchesValidator(t *testing.T) {
	// The #52 adjacent-bug guard: every short-list size must survive config
	// validation, and the old broken "id" entry must be gone.
	for _, size := range ProfilePageSizes {
		if size == "id" {
			t.Fatal("id was never valid anywhere; it must not be offered")
		}
	}
	c := newViewController(t, mixedSizesProfiles)
	if err := c.SetProfileSize("Card", "card", "color", 300); err != nil {
		t.Errorf("card must be a legal short-list size: %v", err)
	}
	if err := c.SetProfileSize("Card", "id", "color", 300); err == nil {
		t.Error("id must be rejected by the settings short list")
	}
}

func TestExportedLabelsArePanelWords(t *testing.T) {
	if got := PageSizeLabel("card"); got != "Business card" {
		t.Errorf("PageSizeLabel(card) = %q", got)
	}
	if got := PageSizeLabel("letter"); got != "Letter" {
		t.Errorf("PageSizeLabel(letter) = %q", got)
	}
	if got := PageSizeLabel("customx"); got != "Customx" {
		t.Errorf("unknown sizes capitalize honestly, got %q", got)
	}
	if got := ModeLabel("gray"); got != "Gray" {
		t.Errorf("ModeLabel(gray) = %q", got)
	}
}
