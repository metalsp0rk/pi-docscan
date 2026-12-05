package ui

import (
	"fmt"
	"testing"
)

// --- Log tab (issue #66) ---

func openLogTab(t *testing.T, h *harness) *settingsLogState {
	t.Helper()
	openSettings(t, h)
	h.st.settings.page = tabLog
	h.render()
	h.render()
	return &h.st.settings.log
}

func TestLogTabFloorDropdown(t *testing.T) {
	h := newHarness(t)
	lg := openLogTab(t, h)

	lg.verbos.Click()
	h.render()
	h.render()
	if !lg.dd.open {
		t.Fatal("the Show button must open the verbosity dropdown")
	}
	idx := -1
	for i, o := range lg.dd.list {
		if o.ID == "debug" {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatalf("dropdown options: %+v", lg.dd.list)
	}
	lg.dd.rows[idx].Click()
	h.render()
	lg.dd.confirm.Click()
	h.render()
	if lg.floor != "debug" || lg.dd.open {
		t.Fatalf("✓ must commit the floor: floor=%q open=%v", lg.floor, lg.dd.open)
	}

	// ✕ keeps the previous floor (rail grammar).
	lg.verbos.Click()
	h.render()
	h.render()
	for i, o := range lg.dd.list {
		if o.ID == "info" {
			lg.dd.rows[i].Click()
			break
		}
	}
	h.render()
	lg.dd.cancel.Click()
	h.render()
	if lg.floor != "debug" {
		t.Fatalf("✕ must keep the floor: %q", lg.floor)
	}
}

func TestLogTabPaging(t *testing.T) {
	h := newHarness(t)
	lg := openLogTab(t, h)
	for i := 0; i < 30; i++ {
		h.logBuf.Add("info", fmt.Sprintf("p%02d", i))
	}
	h.render()
	total := len(h.ctrl.LogLines("info"))
	pages := (total + logPageSize - 1) / logPageSize
	if pages < 2 {
		t.Fatalf("seeding must exceed one page: total=%d", total)
	}
	if lg.page != 0 {
		t.Fatalf("open at newest: page=%d", lg.page)
	}
	for i := 0; i < pages; i++ { // one click past the end must drain
		lg.older.Click()
		h.render()
		h.render()
	}
	if lg.page != pages-1 {
		t.Fatalf("Older must clamp at the last page: %d of %d", lg.page, pages)
	}
	lg.newer.Click()
	h.render()
	h.render()
	if lg.page != pages-2 {
		t.Fatalf("Newer steps back: %d", lg.page)
	}
}

func TestLogTabClear(t *testing.T) {
	h := newHarness(t)
	lg := openLogTab(t, h)
	for i := 0; i < 20; i++ {
		h.logBuf.Add("info", fmt.Sprintf("c%02d", i))
	}
	h.render()
	lg.older.Click()
	h.render()
	h.render()

	lg.clear.Click()
	h.render()
	h.render()
	if got := len(h.ctrl.LogLines("debug")); got != 0 {
		t.Fatalf("Clear empties the ring: %d lines left", got)
	}
	if lg.page != 0 {
		t.Fatalf("Clear resets paging: page=%d", lg.page)
	}
}

// The amplification guard (owner's callout): drawing the Log tab many
// times must not add ONE line. A rendered line is not an event.
func TestLogTabRendersDoNotFeedTheRing(t *testing.T) {
	h := newHarness(t)
	openLogTab(t, h)
	h.logBuf.Add("info", "the only line")
	seq := h.ctrl.LogSeq()
	for i := 0; i < 6; i++ {
		h.render()
	}
	if got := h.ctrl.LogSeq(); got != seq {
		t.Fatalf("rendering the Log tab fed the ring: seq %d -> %d", seq, got)
	}
}
