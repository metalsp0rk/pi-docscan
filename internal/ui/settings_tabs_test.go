package ui

import (
	"testing"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/app"
)

// The four-tab settings screen (issue #58): tab switching, pipeline
// toggle + sub-menu round trip, and the Profiles New/Apply/Delete flow
// driven through real clickables.

func openSettings(t *testing.T, h *harness) {
	t.Helper()
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	h.render()
	h.st.ready.gear.Click()
	h.waitFor("settings open", func(s app.Snapshot) bool { return s.SettingsOpen })
	h.render() // lays out the header, tab bar, and Device cards
}

func TestSettingsTabsSwitch(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)

	tabs := h.st.settings.tabs
	if len(tabs.clicks) != 4 {
		t.Fatalf("tab bar laid out %d cells, want 4", len(tabs.clicks))
	}
	tabs.clicks[tabProfiles].Click()
	h.render() // consumes the tap
	h.render() // lays out the Profiles tab
	if len(h.st.settings.profiles.rows) < 2 {
		t.Fatalf("profiles tab listed %d rows, want the config's 2", len(h.st.settings.profiles.rows))
	}
	if h.st.settings.profiles.selected == "" {
		t.Error("Profiles tab must default the selection to the active profile")
	}
	tabs.clicks[tabDevice].Click()
	h.render()
	h.render()
	if h.st.settings.tab != tabDevice {
		t.Fatalf("tab = %d, want Device", h.st.settings.tab)
	}
}

func TestSettingsPipelineToggleAndSubmenu(t *testing.T) {
	h := newHarness(t)
	openSettings(t, h)
	h.st.settings.tab = tabPipeline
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
	h.st.settings.tab = tabProfiles
	h.render()

	pst := &h.st.settings.profiles
	start := len(h.ctrl.ProfileOptions())

	// New: a panel profile appears, copied from the active one, and is
	// selected for the other buttons.
	pst.newOne.Click()
	h.render()
	h.render()
	if got := len(h.ctrl.ProfileOptions()); got != start+1 {
		t.Fatalf("New made %d profiles (started %d)", got, start)
	}
	if pst.note != "Created." {
		t.Fatalf("note = %q", pst.note)
	}
	panelID := pst.selected
	if n := detailIDUI(h.ctrl, pst.selected).Name; len(n) != 24 {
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
	openSettings(t, h) // Device is the default tab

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
