package ui

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/app"
)

// The hierarchical settings screen (issue #94, on the tab lineage of
// #58, #68, #66, #69): a root item list of sections, each section a
// full page, three-level Back — popup swallows, section returns to the
// list, list leaves Settings. The list is built per frame (the Network
// row appears only when network.control is on) and addresses its rows
// by the LOGICAL section id, so nav tests tap through real root rows
// (openSection), never by assigning the page — except where a test
// deliberately pokes state to prove healing.

// openSection taps the root list's row for one logical section and
// lands on its page. The row MUST exist: it is created during layout,
// so a missing row means the list never rendered one (which is itself
// the bug a nav test wants to catch).
func openSection(t *testing.T, h *harness, id int) {
	t.Helper()
	row, ok := h.st.settings.rootRows[id]
	if !ok {
		t.Fatalf("root list laid out no row for section %d", id)
	}
	row.Click()
	h.render() // consumes the tap: page changes
	h.render() // the section's cards lay out
}

// backToRoot clicks the header Back and asserts it returned to the
// root list (closing Settings is the caller's assertion).
func backToRoot(t *testing.T, h *harness) {
	t.Helper()
	h.st.settings.back.Click()
	h.render()
	h.render() // the root list lays out again
	if h.st.settings.page != pageSettingsRoot {
		t.Fatalf("Back from a section went to page %d, want the root list", h.st.settings.page)
	}
	if !h.ctrl.Snapshot().SettingsOpen {
		t.Fatal("Back from a section must stay in Settings")
	}
}

// rootRowTap taps the root-list row VISUALLY laid out at position i,
// read through the list's own order seam. Rows are addressed by the
// logical id, so a test that goes through the laid-out order cannot
// confuse a shifted position with the wrong section (#69's risk,
// preserved from the strip tests).
func rootRowTap(t *testing.T, h *harness, i int) {
	t.Helper()
	order := h.st.settings.rootOrder
	if i >= len(order) {
		t.Fatalf("root list laid out %d rows, no position %d", len(order), i)
	}
	h.st.settings.rootRows[order[i]].Click()
	h.render() // consumes the tap
	h.render() // the section lays out
}

func openSettings(t *testing.T, h *harness) {
	t.Helper()
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	h.render()
	h.st.ready.gear.Click()
	h.waitFor("settings open", func(s app.Snapshot) bool { return s.SettingsOpen })
	h.render() // lays out the header and the root item list
}

func TestSettingsItemListOpensSectionsAndBackReturns(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)

	if want := len(h.a.tabStrip()); len(h.st.settings.rootRows) != want {
		t.Fatalf("root list laid out %d rows, want %d", len(h.st.settings.rootRows), want)
	}
	openSection(t, h, tabProfiles)
	if len(h.st.settings.profiles.rows) < 2 {
		t.Fatalf("profiles page listed %d rows, want the config's 2", len(h.st.settings.profiles.rows))
	}
	if h.st.settings.profiles.selected == "" {
		t.Error("Profiles page must default the selection to the active profile")
	}
	backToRoot(t, h)
	openSection(t, h, tabDevice)
	if h.st.settings.page != tabDevice {
		t.Fatalf("page = %d, want Device", h.st.settings.page)
	}
	backToRoot(t, h)
	// Back on the root list leaves Settings to Ready.
	h.st.settings.back.Click()
	h.waitFor("settings closed", func(s app.Snapshot) bool { return !s.SettingsOpen })
}

// TestSettingsGearAlwaysReopensAtRoot: deeper nav never hides behind a
// reopen (issue #94).
func TestSettingsGearAlwaysReopensAtRoot(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)
	openSection(t, h, tabProfiles)
	h.ctrl.CloseSettings()
	h.waitFor("settings closed", func(s app.Snapshot) bool { return !s.SettingsOpen })
	h.render()
	h.ctrl.OpenSettings()
	h.waitFor("settings open", func(s app.Snapshot) bool { return s.SettingsOpen })
	h.render()
	if h.st.settings.page != pageSettingsRoot {
		t.Fatalf("reopened Settings on page %d, want the root list", h.st.settings.page)
	}
}

// TestSettingsBackSwallowedByPopup (issue #94): while a popup is open,
// Back belongs to the popup — it neither moves the page nor leaves
// Settings. The popup's own ✕ still closes it, and Back then works
// normally.
func TestSettingsBackSwallowedByPopup(t *testing.T) {
	h := newHarness(t)
	seedConnectedDevice(t, h)
	openSettings(t, h)
	openSection(t, h, tabCapture)

	c := &h.st.settings.capture
	c.resBtn.Click()
	h.render() // consumes the tap
	h.render() // popup lays out
	if !c.dd.open {
		t.Fatal("fixture: the Resolution popup must be open")
	}

	h.st.settings.back.Click()
	h.render()
	h.render()
	if !c.dd.open {
		t.Fatal("Back must not close a popup that owns the screen")
	}
	if h.st.settings.page != tabCapture {
		t.Fatalf("Back moved the page to %d while a popup was open", h.st.settings.page)
	}
	if !h.ctrl.Snapshot().SettingsOpen {
		t.Fatal("Back left Settings while a popup was open")
	}

	c.dd.cancel.Click()
	h.render()
	h.render()
	if c.dd.open {
		t.Fatal("✕ must close the popup")
	}
	backToRoot(t, h)
	h.st.settings.back.Click()
	h.waitFor("settings closed", func(s app.Snapshot) bool { return !s.SettingsOpen })
}

func TestSettingsPipelineToggleAndSubmenu(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)
	h.st.settings.page = tabPipeline
	h.render()

	// The active profile (Letter) starts deskew ON (pipeline default).
	before := activeDetail(h.ctrl).Deskew
	h.st.settings.pipeline.deskew.Click()
	h.render()
	if got := activeDetail(h.ctrl).Deskew; got == before {
		t.Fatal("tapping the row must flip the stage on the active profile")
	}

	// Options on Text recognition opens the sub-menu; Back returns to the
	// Pipeline tab without leaving Settings (issue #58).
	h.st.settings.pipeline.optsText.Click()
	h.render()
	h.render()
	if h.st.settings.pipeline.optsFor != app.StageText {
		t.Fatalf("optsFor = %q", h.st.settings.pipeline.optsFor)
	}
	h.st.settings.pipeline.backFromOpts.Click()
	h.render()
	h.render()
	if h.st.settings.pipeline.optsFor != "" {
		t.Fatal("sub-menu Back must return to the Pipeline tab")
	}
	if !h.ctrl.Snapshot().SettingsOpen {
		t.Fatal("sub-menu Back must NOT leave Settings")
	}

	// OCR mode sub-menu selection reaches the controller.
	h.st.settings.pipeline.optsText.Click()
	h.render()
	h.render()
	modes := h.st.settings.pipeline.modeBars[0].clicks
	if len(modes) < 3 {
		t.Fatal("OCR options must offer Auto/On/Off")
	}
	modes[1].Click() // On
	h.render()
	if got := activeDetail(h.ctrl).OCRMode; got != "on" {
		t.Fatalf("OCR mode after tap = %q, want on", got)
	}
}

func activeDetail(c *app.Controller) app.ProfileDetail {
	snap := c.Snapshot()
	for _, d := range c.ProfileDetails() {
		if d.ID == snap.ProfileID {
			return d
		}
	}
	return app.ProfileDetail{}
}

func TestSettingsProfilesNewApplyUpdateDelete(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)
	h.st.settings.page = tabProfiles
	h.render()

	pst := &h.st.settings.profiles
	start := len(h.ctrl.ProfileOptions())

	// New opens the on-screen keyboard (#59); the profile is created
	// AT ✓ — copied from the active one — and selected for the rest.
	pst.newOne.Click()
	h.render()
	h.render()
	typeKeys(t, h, "⇧", "s", "c", "a", "n")
	h.st.settings.kbd.done.Click()
	h.render()
	if got := len(h.ctrl.ProfileOptions()); got != start+1 {
		t.Fatalf("New made %d profiles (started %d)", got, start)
	}
	if pst.note != "Created." {
		t.Fatalf("note = %q", pst.note)
	}
	panelID := pst.selected
	if n := detailIDUI(h.ctrl, pst.selected).Name; n != "Scan" {
		t.Fatalf("OSK-era random name %q is %d chars, want 24", n, len(n))
	}

	// Apply makes it the scanning profile.
	pst.apply.Click()
	h.render()
	h.waitFor("applied", func(s app.Snapshot) bool { return s.ProfileID == panelID })

	// Update saves it (no store wired here: honest success, session-only).
	pst.update.Click()
	h.render()
	if pst.note != "Saved. It survives restarts." {
		t.Fatalf("update note = %q", pst.note)
	}

	// Delete asks first; Keep it cancels; Yes, delete removes.
	pst.deleteBtn.Click()
	h.render()
	if !pst.confirming {
		t.Fatal("Delete must ask first")
	}
	pst.confirmNo.Click()
	h.render()
	if pst.confirming {
		t.Fatal("Keep it must cancel")
	}
	pst.deleteBtn.Click()
	h.render()
	pst.confirmYes.Click()
	h.render()
	h.render()
	if got := len(h.ctrl.ProfileOptions()); got != start {
		t.Fatalf("after delete %d profiles, want %d", got, start)
	}
	if pst.note != "Deleted." {
		t.Fatalf("delete note = %q", pst.note)
	}
	if pst.selected != h.ctrl.Snapshot().ProfileID {
		t.Fatal("after delete the selection must land on the active profile")
	}
}

func detailIDUI(c *app.Controller, id string) app.ProfileDetail {
	for _, d := range c.ProfileDetails() {
		if d.ID == id {
			return d
		}
	}
	return app.ProfileDetail{}
}

func TestSettingsDeviceTabMaintenance(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)
	openSection(t, h, tabDevice) // the Device page behind the root list

	d := &h.st.settings.device
	d.retry.Click()
	h.render()
	deadline := time.Now().Add(2 * time.Second)
	for {
		h.render()
		if line := d.getLine(); line != "" {
			if line != "Status: Ready" {
				t.Fatalf("retry line = %q", line)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("retry never reported")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Service restart without configured services says so honestly.
	d.restart.Click()
	h.render()
	deadline = time.Now().Add(2 * time.Second)
	for {
		h.render()
		if line := d.getLine(); line != "" {
			if line != "No services are configured to restart." {
				t.Fatalf("restart line = %q", line)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("restart never reported")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The live panel sat on stale frames: tab switches, selections and
// dialogs are UI-LOCAL state — the controller never notifies for them,
// and the frame that consumed the tap had already committed to painting
// the old state. Every local write must wake the window, and idle
// frames must NOT (an always-diffing signature would spin the loop).
func TestSettingsLocalChangesWakeThePanel(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)

	var wakes int32
	h.a.wake = func() { atomic.AddInt32(&wakes, 1) }

	// Steady frame: nothing changed, nothing may wake.
	h.render()
	if n := atomic.LoadInt32(&wakes); n != 0 {
		t.Fatalf("idle Settings frame woke %d times (wake loop)", n)
	}

	// The frame that consumes a root-list tap must schedule the repaint.
	openSection(t, h, tabProfiles)
	if atomic.LoadInt32(&wakes) == 0 {
		t.Fatal("the frame applying a local change must invalidate")
	}

	// Delete-confirmation toggle is local too.
	wakes = 0
	h.st.settings.profiles.deleteBtn.Click()
	h.render()
	if atomic.LoadInt32(&wakes) == 0 {
		t.Fatal("opening the delete confirmation must invalidate")
	}
	wakes = 0
	h.render()
	if n := atomic.LoadInt32(&wakes); n != 0 {
		t.Fatalf("settled confirmation woke %d times", n)
	}
}

func TestQueueSheetBackWakes(t *testing.T) {
	h := newHarness(t)
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	h.render()

	var wakes int32
	h.a.wake = func() { atomic.AddInt32(&wakes, 1) }

	// Open (badge path is QueueCount>0-only in fixtures, so open like
	// the badge does) and settle: the sheet renders every following
	// frame; none of them may wake on their own.
	h.st.ready.queueSheet.open = true
	h.render()
	wakes = 0
	h.render()
	if n := atomic.LoadInt32(&wakes); n != 0 {
		t.Fatalf("idle queue sheet woke %d times (wake loop)", n)
	}

	// Back flips local state and must schedule the repaint to Ready.
	h.st.ready.queueSheet.back.Click()
	h.render()
	if atomic.LoadInt32(&wakes) == 0 {
		t.Fatal("closing the queue sheet must invalidate")
	}
	if h.st.ready.queueSheet.open {
		t.Fatal("Back must close the sheet")
	}
}

func TestClampScroll(t *testing.T) {
	if got := clampScroll(50, 300, 480); got != 0 {
		t.Errorf("fitting content must not scroll: got %d", got)
	}
	if got := clampScroll(-5, 4000, 480); got != 0 {
		t.Errorf("negative clamped to 0, got %d", got)
	}
	if got := clampScroll(9999, 1000, 480); got != 520 {
		t.Errorf("overrun clamped to contentH-vpH, got %d", got)
	}
	if got := clampScroll(100, 1000, 480); got != 100 {
		t.Errorf("in-range kept, got %d", got)
	}
}

// The tap-eating bug: widget.List claims any primary press that wobbles
// past 3dp (gesture.go touchSlop, GrabCmd on Drag) and the grab cancels
// the button underneath. Settings must therefore carry NO drag-claiming
// gesture over its content — enforced at the source level, because a
// headless harness cannot wobble a mouse.
func TestSettingsContentCarriesNoDragClaim(t *testing.T) {
	src, err := os.ReadFile("settings.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "widget.List") {
		t.Fatal("settings must not use widget.List: its drag claim cancels taps (live-report, issue #58). Scroll = wheel filter + page buttons.")
	}
}

func TestSettingsNoScrollWhenContentFits(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)
	sst := &h.st.settings
	// Fixture content fits the 480-tall viewport.
	h.render()
	if sst.contentH > 480 {
		t.Fatalf("fixture content is %d tall; keep it fitting for this test", sst.contentH)
	}
	// Even a page-button click cannot scroll fitting content: the
	// end-of-frame settle clamps to the measured height.
	sst.pageDown.Click()
	h.render()
	if sst.scrollY != 0 {
		t.Fatalf("fitting content scrolled to %d", sst.scrollY)
	}
}

// waitUntil waits for a non-snapshot condition (device cache state).
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("timeout waiting for " + what)
}

// The Device tab must read the controller's in-memory cache, never
// scanimage (owner report: tab sluggish). Pressing Re-scan empties the
// list and shows the spinner at once; the frame stays responsive; the
// list repopulates when the (gated, here) probe finishes.
func TestDeviceTabRescanSpinner(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)
	openSection(t, h, tabDevice) // the spinner lives on the Device page

	// Seed the cache: refresh + one token completes one enumeration.
	h.ctrl.RequestDeviceRefresh(context.Background())
	h.devGate <- struct{}{}
	waitUntil(t, "devices seeded", func() bool { return len(h.ctrl.DeviceOptions()) == 1 })
	h.render()

	h.st.settings.device.rescan.Click()
	h.render() // the tap-consuming frame must not block on the probe
	waitUntil(t, "refresh started", func() bool { return h.ctrl.DevicesBusy() })
	if n := len(h.ctrl.DeviceOptions()); n != 0 {
		t.Fatalf("the list must empty while probing, got %d entries", n)
	}
	h.render() // spinner overlay lays out cleanly

	h.devGate <- struct{}{}
	waitUntil(t, "probe settled", func() bool { return !h.ctrl.DevicesBusy() })
	if n := len(h.ctrl.DeviceOptions()); n != 1 {
		t.Fatalf("cache must repopulate, got %d entries", n)
	}
	h.render()
}

// The page arrows take a fixed side rail BESIDE the content column —
// the overlay version covered the scanner status row (owner report).
func TestSettingsRailTakesItsOwnWidth(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)
	sst := &h.st.settings
	if sst.railActive {
		t.Fatal("fitting content must show no rail")
	}
	sst.contentH = 4000 // next frame lays the rail out
	h.render()
	if !sst.railActive {
		t.Fatal("overflowing content must lay out the rail")
	}
	h.render() // settles: real content fits, rail goes away
	if sst.railActive {
		t.Fatal("rail must disappear when the measured content fits")
	}
}

// With no scanner, the Ready status strip says what to do about it.
func TestStatusStripPointsAtSettings(t *testing.T) {
	h := newHarness(t)
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	h.ctrl.SetScanner(app.ScannerInfo{Available: false})
	snap := h.ctrl.Snapshot()
	msg, _ := statusFor(snap, false)
	if msg != app.SentenceScannerConfigure {
		t.Fatalf("strip = %q, want the configure sentence", msg)
	}
}

// --- Capture tab (issue #68) -------------------------------------------

// seedConnectedDevice names the stub device as the connected scanner and
// completes one gated enumeration, so the Capture tab has real caps to
// render (the harness device stub carries sizes/modes/resolutions).
func seedConnectedDevice(t *testing.T, h *harness) {
	t.Helper()
	h.ctrl.SetScanner(app.ScannerInfo{Available: true, Name: "stub:dev", State: app.ScannerReady})
	h.ctrl.RequestDeviceRefresh(context.Background())
	h.devGate <- struct{}{}
	waitUntil(t, "device caps cached", func() bool { return !h.ctrl.DevicesBusy() })
}

func TestCaptureTabOffersDeviceResolutions(t *testing.T) {
	h := newHarness(t)
	seedConnectedDevice(t, h)
	openSettings(t, h)
	h.st.settings.page = tabCapture
	h.render()
	h.render()

	c := &h.st.settings.capture
	c.resBtn.Click()
	h.render() // consumes the tap
	h.render() // popup lays out its rows
	if !c.dd.open || c.kind != ddRes {
		t.Fatal("Resolution must open the dropdown in resolution mode")
	}
	ids := map[string]bool{}
	for _, o := range c.dd.list {
		ids[o.ID] = true
	}
	if !ids["1200"] {
		t.Fatalf("the device's 1200 dpi must be offered: %v", ids)
	}
	if ids["600"] {
		t.Fatal("a resolution the device does NOT offer must not appear once caps are known")
	}

	// Choose 1200 and confirm: it must land on the profile.
	idx := -1
	for i, o := range c.dd.list {
		if o.ID == "1200" {
			idx = i
		}
	}
	c.dd.rows[idx].Click()
	h.render()
	c.dd.confirm.Click()
	h.render()
	for _, d := range h.ctrl.ProfileDetails() {
		if d.Name == "Letter" && d.Resolution != 1200 {
			t.Fatalf("resolution after ✓ = %d, want 1200", d.Resolution)
		}
	}
}

// ✕ keeps the previous setting (owner layout, exercised on a real field).
func TestCaptureTabCancelKeepsSetting(t *testing.T) {
	h := newHarness(t)
	seedConnectedDevice(t, h)
	openSettings(t, h)
	h.st.settings.page = tabCapture
	h.render()
	h.render()

	before := ""
	for _, d := range h.ctrl.ProfileDetails() {
		if d.Name == "Letter" {
			before = d.Mode
		}
	}
	c := &h.st.settings.capture
	c.modeBtn.Click()
	h.render()
	h.render()
	if len(c.dd.list) < 2 {
		t.Fatalf("mode dropdown needs options, got %d", len(c.dd.list))
	}
	other := 0
	for i, o := range c.dd.list {
		if o.ID != before {
			other = i
		}
	}
	c.dd.rows[other].Click() // pending, not applied
	h.render()
	c.dd.cancel.Click()
	h.render()
	for _, d := range h.ctrl.ProfileDetails() {
		if d.Name == "Letter" && d.Mode != before {
			t.Fatalf("✕ must keep the previous mode: %q -> %q", before, d.Mode)
		}
	}
}

// The Capture profile picker drives the SAME selection the Profiles list
// uses; ✓ applies, and the field card follows.
func TestCaptureTabProfilePicker(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)
	h.st.settings.page = tabCapture
	h.render()
	h.render()

	c := &h.st.settings.capture
	before := h.st.settings.profiles.selected
	c.profileBtn.Click()
	h.render()
	h.render()
	if !c.dd.open || c.kind != ddProfile {
		t.Fatal("the profile button must open the profile dropdown")
	}
	take := -1
	for i, o := range c.dd.list {
		if o.ID != before {
			take = i
		}
	}
	c.dd.rows[take].Click()
	h.render()
	c.dd.confirm.Click()
	h.render()
	if got := h.st.settings.profiles.selected; got == before || got == "" {
		t.Fatalf("✓ must move the shared selection: %q -> %q", before, got)
	}
}

// Without capabilities the honest fallback stands: the short list with a
// "from config" note (the note text is the contract).
func TestCaptureTabFallbackNote(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h) // scanner is "Test Scanner": no cache entry, no caps
	h.st.settings.page = tabCapture
	h.render()
	h.render()
	ch := h.ctrl.ProfileFieldOptions()
	if ch.SizesFromDevice || ch.ResolutionsFromDevice {
		t.Fatal("no caps must mean config fallback")
	}
	if len(ch.Resolutions) != 3 { // 200/300/600
		t.Fatalf("fallback resolutions = %v", ch.Resolutions)
	}
}

// The Source dropdown appears only once the device reports sources;
// pinning rides the full loop, and "Auto" clears it (issue #75).
func TestCaptureTabSourcePin(t *testing.T) {
	h := newHarness(t)
	seedConnectedDevice(t, h)
	openSettings(t, h)
	h.st.settings.page = tabCapture
	h.render()
	h.render()

	c := &h.st.settings.capture
	c.sourceBtn.Click()
	h.render()
	h.render()
	if !c.dd.open || c.kind != ddSource {
		t.Fatal("the Source row must open the source dropdown")
	}
	ids := []string{}
	idx := -1
	for i, o := range c.dd.list {
		ids = append(ids, o.ID)
		if o.ID == "ADF" {
			idx = i
		}
	}
	if idx < 0 || ids[0] != "auto" {
		t.Fatalf("choices must be Auto + device sources verbatim: %v", ids)
	}
	c.dd.rows[idx].Click()
	h.render()
	c.dd.confirm.Click()
	h.render()
	for _, d := range h.ctrl.ProfileDetails() {
		if d.Name == "Letter" && d.Source != "ADF" {
			t.Fatalf("source after ✓ = %q, want ADF", d.Source)
		}
	}

	// Auto clears it.
	c.sourceBtn.Click()
	h.render()
	h.render()
	for i, o := range c.dd.list {
		if o.ID == "auto" {
			c.dd.rows[i].Click()
		}
	}
	h.render()
	c.dd.confirm.Click()
	h.render()
	for _, d := range h.ctrl.ProfileDetails() {
		if d.Name == "Letter" && d.Source != "" {
			t.Fatalf("Auto must clear the pin, got %q", d.Source)
		}
	}
}

// --- on-screen keyboard (issue #59) ---

func openKeyboard(t *testing.T, h *harness) {
	t.Helper()
	openSettings(t, h)
	h.st.settings.page = tabProfiles
	h.render()
	h.render()
	h.st.settings.profiles.newOne.Click()
	h.render() // consumes the tap
	h.render() // keyboard lays out
	if !h.st.settings.kbd.open {
		t.Fatal("New must open the keyboard")
	}
}

func typeKeys(t *testing.T, h *harness, labels ...string) {
	t.Helper()
	k := &h.st.settings.kbd
	for _, l := range labels {
		b := k.keyClick(l)
		if b == nil {
			t.Fatalf("no key %q", l)
		}
		b.Click()
		h.render()
	}
}

func TestKeyboardCreatesNamedProfile(t *testing.T) {
	h := newHarness(t)
	before := len(h.ctrl.Snapshot().Profiles)
	openKeyboard(t, h)

	// "⇧" then letters: shift applies to the next letter only.
	typeKeys(t, h, "⇧", "m", "y", "space", "f", "a", "x")
	if got := h.st.settings.kbd.value; got != "My fax" {
		t.Fatalf("typed value = %q, want %q", got, "My fax")
	}
	h.st.settings.kbd.done.Click()
	h.render()
	if h.st.settings.kbd.open {
		t.Fatal("✓ must close the keyboard")
	}
	h.waitFor("profile named", func(s app.Snapshot) bool { return len(s.Profiles) == before+1 })
	var found bool
	for _, label := range h.ctrl.Snapshot().Profiles {
		if label == "My fax" {
			found = true
		}
	}
	if !found {
		t.Fatalf("typed name must become the label: %v", h.ctrl.Snapshot().Profiles)
	}
}

func TestKeyboardCancelCreatesNothing(t *testing.T) {
	h := newHarness(t)
	before := len(h.ctrl.Snapshot().Profiles)
	openKeyboard(t, h)
	typeKeys(t, h, "a", "b", "c")
	h.st.settings.kbd.cancel.Click()
	h.render()
	if h.st.settings.kbd.open {
		t.Fatal("✕ must close the keyboard")
	}
	if got := len(h.ctrl.Snapshot().Profiles); got != before {
		t.Fatalf("✕ must create nothing: %d -> %d profiles", before, got)
	}
	if h.st.settings.profiles.note == "Created." {
		t.Fatal("cancel must leave no created-note")
	}
}

// Rename seeds the current name; Clear + retyping renames in place
// (the ID rides along — the active selection never changes).
func TestKeyboardRename(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)
	h.st.settings.page = tabProfiles
	h.render()
	h.render()
	pst := &h.st.settings.profiles
	// Select the second profile (rows exist after layout).
	if len(pst.rows) < 2 {
		t.Fatalf("rows = %d", len(pst.rows))
	}
	pst.rows[1].Click()
	h.render()
	beforeID := pst.selected

	pst.renameBtn.Click()
	h.render()
	h.render()
	k := &h.st.settings.kbd
	if !k.open || k.value == "" {
		t.Fatalf("Rename must open the keyboard prefilled, open=%v value=%q", k.open, k.value)
	}
	typeKeys(t, h, "Clear")
	typeKeys(t, h, "⇧", "w", "e", "e", "k", "l", "y")
	k.done.Click()
	h.render()
	if pst.selected != beforeID {
		t.Fatal("rename must not move the selection/ID")
	}
	var found bool
	for _, label := range h.ctrl.Snapshot().Profiles {
		if label == "Weekly" {
			found = true
		}
	}
	if !found {
		t.Fatalf("renamed label missing: %v", h.ctrl.Snapshot().Profiles)
	}
}

// --- pipeline knobs (issue #60) ---

func TestPipelineDeskewKnob(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)
	h.st.settings.page = tabPipeline
	h.render()
	h.render()

	p := &h.st.settings.pipeline
	p.optsDeskew.Click()
	h.render()
	h.render()
	p.knobBtn.Click()
	h.render()
	h.render()
	if !p.dd.open || p.ddKind != 1 {
		t.Fatal("the range row must open the range dropdown")
	}
	idx := -1
	for i, o := range p.dd.list {
		if o.ID == "2" {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatalf("offered ranges: %+v", p.dd.list)
	}
	p.dd.rows[idx].Click()
	h.render()
	p.dd.confirm.Click()
	h.render()
	r, _ := h.ctrl.PipelineParams()
	if r != 2 {
		t.Fatalf("range after ✓ = %v, want 2", r)
	}
}

func TestPipelineSharpenKnob(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)
	h.st.settings.page = tabPipeline
	h.render()
	h.render()

	p := &h.st.settings.pipeline
	p.optsSharpen.Click()
	h.render()
	h.render()
	p.knobBtn.Click()
	h.render()
	h.render()
	if !p.dd.open || p.ddKind != 2 {
		t.Fatal("the strength row must open the strength dropdown")
	}
	_, before := h.ctrl.PipelineParams()
	for i, o := range p.dd.list {
		if o.ID != before {
			p.dd.rows[i].Click()
			break
		}
	}
	h.render()
	p.dd.confirm.Click()
	h.render()
	_, s := h.ctrl.PipelineParams()
	if s == before {
		t.Fatalf("strength unchanged: %q", s)
	}
	// ✕ path: open, toggle, cancel — nothing changes.
	p.knobBtn.Click()
	h.render()
	h.render()
	for i, o := range p.dd.list {
		if o.ID != s {
			p.dd.rows[i].Click()
			break
		}
	}
	h.render()
	p.dd.cancel.Click()
	h.render()
	if _, after := h.ctrl.PipelineParams(); after != s {
		t.Fatalf("✕ must keep the strength: %q -> %q", s, after)
	}
}
