package app

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Issue #66: the log ring — a fixed window fed only at the sink.

func TestLogBufRingKeepsNewest(t *testing.T) {
	b := NewLogBuf()
	// Creep the clock ~3ms per line: enough that no per-second rate
	// window ever fills, so ONLY the ring bound is under test.
	cur := time.Unix(2000, 0)
	b.now = func() time.Time { cur = cur.Add(3 * time.Millisecond); return cur }
	for i := 0; i < logRingSize+5; i++ {
		b.Add("info", fmt.Sprintf("l%03d", i))
	}
	snap := b.Snapshot("debug", 1000)
	if len(snap) != logRingSize {
		t.Fatalf("ring bound broken: %d lines", len(snap))
	}
	if snap[0].Msg != fmt.Sprintf("l%03d", logRingSize+4) {
		t.Fatalf("newest first violated: %q", snap[0].Msg)
	}
	if last := snap[len(snap)-1].Msg; last != "l005" {
		t.Fatalf("overflow must drop OLDEST: last = %q", last)
	}
	if b.Dropped() != 5 {
		t.Fatalf("dropped = %d, want 5", b.Dropped())
	}
}

func TestLogBufFloorAndMax(t *testing.T) {
	b := NewLogBuf()
	b.Add("debug", "quiet thing")
	b.Add("info", "loud thing")
	b.Add("warning", "worrying thing")
	if got := b.Snapshot("info", 10); len(got) != 2 {
		t.Fatalf("Normal floor must hide debug: %+v", got)
	}
	if got := b.Snapshot("debug", 2); len(got) != 2 || got[0].Msg != "worrying thing" {
		t.Fatalf("debug floor + max: %+v", got)
	}
}

func TestLogBufRateCap(t *testing.T) {
	b := NewLogBuf()
	cur := time.Unix(1000, 0)
	b.now = func() time.Time { return cur }
	for i := 0; i < logRatePerSec; i++ {
		b.Add("info", fmt.Sprintf("x%d", i))
	}
	seq := b.Seq()
	b.Add("info", "over-cap") // same second: refused, not stored
	if b.Seq() != seq || b.Dropped() != 1 {
		t.Fatalf("rate cap must drop new lines: seq moved or count wrong")
	}
	cur = cur.Add(time.Second)
	b.Add("info", "next second") // window reset
	if b.Seq() == seq {
		t.Fatal("rate window must reset after a second")
	}
}

func TestLogBufCategoryFilter(t *testing.T) {
	b := NewLogBuf()
	seq := b.Seq()
	b.Add("info", LogUICategory+" opened the log tab")
	if b.Seq() != seq || len(b.Snapshot("debug", 10)) != 0 {
		t.Fatal("ui.log lines must never enter the ring (amplification)")
	}
	b.Add("info", "scan: job started")
	if len(b.Snapshot("info", 10)) != 1 {
		t.Fatal("normal lines still pass the filter")
	}
}

func TestLogBufClear(t *testing.T) {
	b := NewLogBuf()
	b.Add("info", "a")
	b.Add("info", "b")
	seq := b.Seq()
	if n := b.Clear(); n != 2 {
		t.Fatalf("Clear reported %d", n)
	}
	if len(b.Snapshot("debug", 10)) != 0 || b.Dropped() != 0 || b.Seq() == seq {
		t.Fatal("clear must empty, reset the drop count, and bump the seq")
	}
}

func TestLevelRank(t *testing.T) {
	if !(LevelRank("debug") < LevelRank("info") && LevelRank("info") < LevelRank("warning") && LevelRank("warning") < LevelRank("error")) {
		t.Fatal("level order")
	}
	if LevelRank("bogus") != LevelRank("info") {
		t.Fatal("unknown levels ride as info")
	}
}

// The controller's window API: nil-safe without a ring, honest with one.

func TestControllerLogWindowNilRing(t *testing.T) {
	c := newViewController(t, twoProfilesYAML) // no LogBuf in deps
	if c.LogLines("debug") != nil || c.LogDropped() != 0 || c.LogSeq() != 0 || c.ClearLog() != 0 {
		t.Fatal("nil ring must read as nothing, not panic")
	}
}

func TestControllerLogWindow(t *testing.T) {
	h := newHarness(t)
	c := h.c
	c.ClearLog()
	h.logBuf.Add("info", "marker one")
	h.logBuf.Add("debug", "marker two")
	entries := c.LogLines("info")
	if len(entries) == 0 || entries[0].Msg != "marker one" {
		t.Fatalf("newest-first read: %+v", entries)
	}
	var debug bool
	for _, e := range c.LogLines("debug") {
		if e.Level == "debug" {
			debug = true
		}
	}
	if !debug {
		t.Fatal("debug floor must show debug lines")
	}
	// Clear: the ring empties; the journal line rides the sink but the
	// category filter keeps it OUT of the ring — no self-feeding.
	c.ClearLog()
	if got := len(c.LogLines("debug")); got != 0 {
		t.Fatalf("clear must empty the ring: %d left", got)
	}
	h.mu.Lock()
	var sawUI bool
	for _, l := range *h.logs {
		if strings.Contains(l, LogUICategory) {
			sawUI = true
		}
	}
	h.mu.Unlock()
	if !sawUI {
		t.Fatal("the journal should record the clear")
	}
	if len(c.LogLines("debug")) != 0 {
		t.Fatal("the ui.log line must not re-enter the ring")
	}
}
