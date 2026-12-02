package app

import (
	"strings"
	"sync"
	"time"
)

// The in-panel log ring (issue #66): a fixed-size, newest-first window
// onto the SAME lines the service journal gets. It is fed only at the
// logging sink — the wrapped logf in cmd, which every subsystem
// (controller, scan, process, ocr) already funnels through. The Log
// tab READS the ring; it never writes to it. That one-way street is
// the whole anti-amplification design: a rendered line is not an
// event, so the view cannot feed itself.

// LogUICategory prefixes lines emitted from the log view's own code
// path (issue #66). Add drops them before the ring: the view can
// never feed itself, even by accident. The service journal still
// receives them — the filter protects the ring, not the record.
const LogUICategory = "ui.log:"

// LogEntry is one line of the in-memory log window.
type LogEntry struct {
	At    time.Time
	Level string // debug | info | warning | error (spec § Logging)
	Msg   string
}

// Ring bounds: 500 lines ≈ the last few scans; the rate cap (per
// wall-clock second) is the backstop under the one-way-street rule —
// a runaway writer drops lines, it never blocks the job that owns it.
const (
	logRingSize    = 500
	logRatePerSec  = 500
	logRateSuspend = time.Second
)

// LogBuf is the ring plus its rate-cap window. Safe from any goroutine.
type LogBuf struct {
	mu      sync.Mutex
	lines   []LogEntry // oldest first
	dropped int64
	win     time.Time // current rate window
	count   int       // adds inside win
	seq     int64     // bumped on every add/clear (the panel's wake hint)
	now     func() time.Time
}

// NewLogBuf builds an empty ring.
func NewLogBuf() *LogBuf { return &LogBuf{now: time.Now} }

// Add appends one line at the sink. Overflow drops OLDEST lines; the
// rate cap drops NEW lines for a full second when a writer runs away.
// Never blocks: every caller is mid-job.
func (b *LogBuf) Add(level, msg string) {
	if strings.HasPrefix(msg, LogUICategory) {
		return // category filter: the ring never feeds the view that shows it
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if b.win.IsZero() || now.Sub(b.win) >= logRateSuspend {
		b.win = now
		b.count = 0
	}
	b.count++
	if b.count > logRatePerSec {
		b.dropped++
		return
	}
	b.lines = append(b.lines, LogEntry{At: now, Level: level, Msg: msg})
	if len(b.lines) > logRingSize {
		over := len(b.lines) - logRingSize
		b.lines = append(b.lines[:0], b.lines[over:]...)
		b.dropped += int64(over)
	}
	b.seq++
}

// Snapshot returns up to max newest-first entries at or above the
// level floor ("debug" shows everything; anything else means
// info/warning/error). The copy keeps the caller off the ring's lock.
func (b *LogBuf) Snapshot(floor string, max int) []LogEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]LogEntry, 0, max)
	for i := len(b.lines) - 1; i >= 0 && len(out) < max; i-- {
		e := b.lines[i]
		if floor != "debug" && e.Level == "debug" {
			continue
		}
		out = append(out, e)
	}
	return out
}

// Clear empties the ring (memory only — the journal keeps everything)
// and reports how many lines were visible.
func (b *LogBuf) Clear() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(b.lines)
	b.lines = nil
	b.dropped = 0
	b.seq++
	return n
}

// Dropped counts lines the caps refused (ring overflow + rate cap).
func (b *LogBuf) Dropped() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dropped
}

// Seq bumps on every add/clear: the panel's wake test without polling
// the whole ring (see ui.App.spin).
func (b *LogBuf) Seq() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seq
}

// LevelRank orders levels for tests and the panel's sort-free newest
// first contract (higher = louder).
func LevelRank(level string) int {
	switch level {
	case "debug":
		return 0
	case "info":
		return 1
	case "warning":
		return 2
	case "error":
		return 3
	}
	return 1
}
