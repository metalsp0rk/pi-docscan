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

// Panel-managed profiles (issue #58): UUID keys, SQLite persistence,
// New/Update/Apply/Delete semantics, and restart-survival.

const twoProfilesYAML = `
scanner:
  device: auto
pipeline:
  deskew: true
  ocr: "off"
profiles:
  - name: Copy
    page_size: letter
    mode: gray
    resolution: 300
  - name: Receipt
    page_size: receipt
    mode: gray
    resolution: 200
destinations:
  - name: Share
    type: path
    path: ` + "/tmp/{name}" + `
`

type storedEnv struct {
	t       *testing.T
	dir     string
	cfgPath string
	stores  []*jobs.Store
}

func newStoredEnv(t *testing.T, profilesYAML string) *storedEnv {
	t.Helper()
	return newStoredEnvUI(t, profilesYAML, "Copy")
}

func newStoredEnvUI(t *testing.T, profilesYAML, uiProfile string) *storedEnv {
	t.Helper()
	dir := t.TempDir()
	spool := filepath.Join(dir, "spool")
	if err := os.MkdirAll(spool, 0o700); err != nil {
		t.Fatal(err)
	}
	body := profilesYAML + `
spool:
  dir: ` + spool + `
ui:
  default_profile: ` + uiProfile + `
  default_destination: Share
state:
  db: ` + filepath.Join(dir, "state.db")
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return &storedEnv{t: t, dir: dir, cfgPath: cfgPath}
}

// open builds a fresh controller over the same config AND the same state
// database: a second open after close is a faithful appliance restart.
func (e *storedEnv) open() *Controller {
	e.t.Helper()
	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		e.t.Fatal(err)
	}
	store, err := jobs.Open(filepath.Join(e.dir, "state.db"))
	if err != nil {
		e.t.Fatal(err)
	}
	e.stores = append(e.stores, store)
	c, err := New(cfg, Deps{
		Store: store,
		CaptureFor: func(string, string) Capturer {
			e.t.Error("capture must not run in a profile test")
			return nil
		},
		Processor: viewProcessor{},
		Deliverer: viewDeliverer{},
		Profiles:  store,
		Now:       time.Now,
		Log:       func(string, string) {},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *storedEnv) close() {
	e.t.Helper()
	for _, s := range e.stores {
		s.Close()
	}
	e.stores = nil
}

func labelsOf(c *Controller) []string {
	var out []string
	for _, o := range c.ProfileOptions() {
		out = append(out, o.Label)
	}
	return out
}

func TestNewProfileCopiesActiveAndSurvivesRestart(t *testing.T) {
	e := newStoredEnv(t, twoProfilesYAML)
	c := e.open()
	ctx := context.Background()

	if err := c.SetProfileSize("Copy", "a4", "color", 300); err != nil {
		t.Fatal(err)
	}
	id, err := c.NewProfile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	opts := c.ProfileOptions()
	if len(opts) != 3 {
		t.Fatalf("options = %+v", opts)
	}
	var created *ProfileOption
	for i := range opts {
		if opts[i].ID == id {
			created = &opts[i]
		}
	}
	if created == nil {
		t.Fatal("new profile not listed")
	}
	if len(created.Label) != 24 || strings.IndexFunc(created.Label, func(r rune) bool {
		return !strings.ContainsRune(nameAlphabet, r)
	}) >= 0 {
		t.Errorf("random name %q is not 24 alphabet chars (until OSK #59)", created.Label)
	}
	if created.Active {
		t.Error("New must not steal the active selection")
	}
	if !strings.HasPrefix(id, "") || len(id) != 36 {
		t.Errorf("profile id %q is not a UUID", id)
	}

	e.close()
	c2 := e.open()
	if got := labelsOf(c2); len(got) != 3 || got[2] != created.Label {
		t.Fatalf("after restart labels = %v", got)
	}
	details := c2.ProfileDetails()
	var d ProfileDetail
	for _, x := range details {
		if x.ID == id {
			d = x
		}
	}
	if d.PageSize != "a4" || d.Mode != "color" || d.Resolution != 300 {
		t.Errorf("copy lost settings: %+v", d)
	}
}

func TestUpdateOverlaysYamlProfileAcrossRestart(t *testing.T) {
	e := newStoredEnv(t, twoProfilesYAML)
	c := e.open()
	ctx := context.Background()

	if err := c.SetProfileSize("Receipt", "letter", "gray", 300); err != nil {
		t.Fatal(err)
	}
	// Without Update the edit stays in this session: restart must undo it.
	e.close()
	if got := detailOf(e.open(), "Receipt").Resolution; got != 200 {
		t.Fatalf("session-only edit leaked across restart: %d", got)
	}

	e.close()
	c2 := e.open()
	if err := c2.SetProfileSize("Receipt", "letter", "gray", 300); err != nil {
		t.Fatal(err)
	}
	if err := c2.UpdateProfile(ctx, "Receipt"); err != nil {
		t.Fatal(err)
	}
	e.close()
	c3 := e.open()
	d := detailOf(c3, "Receipt")
	if d.PageSize != "letter" || d.Resolution != 300 {
		t.Errorf("Update did not persist: %+v", d)
	}
	if detailOf(c3, "Copy").Resolution != 300 || detailOf(c3, "Copy").PageSize != "letter" {
		t.Error("untouched YAML profile drifted")
	}
}

func detailOf(c *Controller, label string) ProfileDetail {
	for _, d := range c.ProfileDetails() {
		if d.Name == label {
			return d
		}
	}
	return ProfileDetail{}
}

func TestDeleteYamlProfileTombstones(t *testing.T) {
	e := newStoredEnv(t, twoProfilesYAML)
	c := e.open()
	ctx := context.Background()

	if err := c.DeleteProfile(ctx, "Receipt"); err != nil {
		t.Fatal(err)
	}
	if got := labelsOf(c); len(got) != 1 || got[0] != "Copy" {
		t.Fatalf("labels after delete: %v", got)
	}
	// Deleting the last remaining profile is refused.
	if err := c.DeleteProfile(ctx, "Copy"); err == nil {
		t.Fatal("the last profile must not be deletable")
	}

	e.close()
	c2 := e.open()
	if got := labelsOf(c2); len(got) != 1 || got[0] != "Copy" {
		t.Fatalf("tombstone did not survive restart: %v", got)
	}
}

func TestDeletePanelProfileAndActiveReselect(t *testing.T) {
	e := newStoredEnv(t, twoProfilesYAML)
	c := e.open()
	ctx := context.Background()

	id, err := c.NewProfile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ApplyProfile(id); err != nil {
		t.Fatal(err)
	}
	if c.Snapshot().ProfileID != id {
		t.Fatal("Apply did not activate")
	}
	if err := c.DeleteProfile(ctx, id); err != nil {
		t.Fatal(err)
	}
	if c.Snapshot().ProfileID == id {
		t.Fatal("deleting the active profile must move the selection")
	}

	// The panel record is gone from the store entirely (no tombstone).
	e.close()
	c2 := e.open()
	if got := labelsOf(c2); len(got) != 2 {
		t.Fatalf("panel delete not persisted: %v", got)
	}

	// Update-on-panel-profile edits ride the same record: change and
	// restart WITHOUT Update — panel profiles persist every edit.
	opts := c2.ProfileOptions()
	panelID, err := c2.NewProfile(ctx)
	_ = opts
	if err != nil {
		t.Fatal(err)
	}
	if err := c2.SetProfileSize(panelID, "a5", "gray", 200); err != nil {
		t.Fatal(err)
	}
	e.close()
	c3 := e.open()
	var found bool
	for _, o := range c3.ProfileOptions() {
		if o.FromYAML {
			continue
		}
		found = detailID(c3, o.ID).PageSize == "a5"
	}
	if !found {
		t.Fatal("panel profile edit must persist without explicit Update")
	}
}

func detailID(c *Controller, id string) ProfileDetail {
	for _, d := range c.ProfileDetails() {
		if d.ID == id {
			return d
		}
	}
	return ProfileDetail{}
}

func TestDuplicateNamesAreDistinctProfiles(t *testing.T) {
	body := `
scanner:
  device: auto
profiles:
  - name: Scan
    page_size: letter
    mode: gray
    resolution: 300
  - name: Scan
    page_size: a4
    mode: color
    resolution: 600
destinations:
  - name: Share
    type: path
    path: /tmp/{name}
`
	e := newStoredEnvUI(t, body, "Scan")
	c := e.open()
	opts := c.ProfileOptions()
	if len(opts) != 2 || opts[0].Label != "Scan" || opts[1].Label != "Scan" {
		t.Fatalf("duplicate names must both list: %+v", opts)
	}
	if opts[0].ID == opts[1].ID {
		t.Fatal("ids must differ")
	}
	if err := c.SelectProfile(opts[1].ID); err != nil {
		t.Fatal(err)
	}
	if detailID(c, opts[1].ID).PageSize != "a4" {
		t.Fatal("selection by id landed on the wrong profile")
	}
	if err := c.SetProfileSize(opts[0].ID, "a5", "gray", 200); err != nil {
		t.Fatal(err)
	}
	if detailID(c, opts[1].ID).PageSize != "a4" {
		t.Fatal("editing one same-named profile touched the other")
	}
}

func TestYamlExplicitIDIsHonoured(t *testing.T) {
	body := `
scanner:
  device: auto
profiles:
  - name: Copy
    id: 11111111-2222-3333-4444-555555555555
    page_size: letter
    mode: gray
    resolution: 300
destinations:
  - name: Share
    type: path
    path: /tmp/{name}
`
	e := newStoredEnv(t, body)
	c := e.open()
	ctx := context.Background()
	opts := c.ProfileOptions()
	if opts[0].ID != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("explicit id ignored: %+v", opts[0])
	}
	if err := c.UpdateProfile(ctx, opts[0].ID); err != nil {
		t.Fatal(err)
	}
	e.close()
	c2 := e.open()
	if got := c2.ProfileOptions(); got[0].ID != opts[0].ID {
		t.Fatalf("overlay lost the explicit id: %+v", got[0])
	}
}

func TestRenameProfile(t *testing.T) {
	e := newStoredEnv(t, twoProfilesYAML)
	c := e.open()
	ctx := context.Background()
	id, err := c.NewProfile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.RenameProfile(ctx, id, "  Weekly  fax "); err != nil {
		t.Fatal(err)
	}
	if got := detailID(c, id).Name; got != "Weekly fax" {
		t.Fatalf("rename = %q", got)
	}
	if err := c.RenameProfile(ctx, id, ""); err == nil {
		t.Error("empty names refused")
	}
	if err := c.RenameProfile(ctx, id, strings.Repeat("x", 41)); err == nil {
		t.Error("over-long names refused")
	}
	e.close()
	if got := labelsOf(e.open()); got[2] != "Weekly fax" {
		t.Fatalf("rename not persisted: %v", got)
	}
}
