package ui

import (
	"context"
	"image"
	"sync"
	"time"

	gioapp "gioui.org/app"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/metalsp0rk/pi-docscan/internal/app"
	"github.com/metalsp0rk/pi-docscan/internal/config"
)

// App renders the panel: it owns the window, draws app.Snapshot each frame,
// and turns gestures back into controller calls. All decisions live in the
// controller; the panel only routes input and paints state (spec § Code
// shape).
type App struct {
	cfg    *config.Config
	ctrl   *app.Controller
	runCtx context.Context // alive for the window's lifetime (Run sets it)
	wake   func()          // invalidate the window (set in Run)

	mu  sync.Mutex
	win *gioapp.Window // set by Run; Quit may race it
}

// Options carry launch-time panel choices.
type Options struct {
	// FontDir optionally overrides where LoadPanelFont looks first.
	FontDir string
	// Fullscreen asks the window manager for the whole display (the
	// appliance runs under cage, where this is the norm).
	Fullscreen bool
}

// New wires the panel to a controller.
func New(cfg *config.Config, ctrl *app.Controller) *App {
	return &App{cfg: cfg, ctrl: ctrl}
}

// Run opens the window and blocks until it closes. The font is a startup
// requirement: a missing or broken panel font fails here naming the paths
// searched (spec § Build and install → Fonts). On Linux the event loop runs
// on any goroutine; main calls app.Main() for the platforms that need the
// main thread (a no-op here).
func (a *App) Run(ctx context.Context, opts Options) error {
	dirs := []string{}
	if opts.FontDir != "" {
		dirs = append(dirs, opts.FontDir)
	}
	fontData, _, err := LoadPanelFont(dirs...)
	if err != nil {
		return err
	}
	th, err := buildTheme(fontData)
	if err != nil {
		return err
	}
	a.runCtx = ctx

	w := new(gioapp.Window)
	a.mu.Lock()
	a.win = w
	a.mu.Unlock()
	w.Option(gioapp.Title("docscan"))
	w.Option(gioapp.Size(unit.Dp(a.cfg.Display.Width), unit.Dp(a.cfg.Display.Height)))
	if opts.Fullscreen {
		w.Option(gioapp.Fullscreen.Option())
	}

	st := newPanelState()
	a.wake = w.Invalidate
	a.ctrl.SetNotify(w.Invalidate)
	// If cancellation already happened during startup (before win was
	// set), the Quit watcher's call was a no-op: close now.
	if ctx.Err() != nil {
		a.Quit()
	}

	// Drive the controller's time-based behavior (Sent auto-return).
	tickerDone := make(chan struct{})
	defer close(tickerDone)
	go a.tick(tickerDone)
	go a.spin(tickerDone)

	ops := new(op.Ops)
	for {
		e := w.Event()
		switch e := e.(type) {
		case gioapp.DestroyEvent:
			return e.Err
		case gioapp.FrameEvent:
			ops.Reset()
			gtx := gioapp.NewContext(ops, e)
			a.render(th, st, gtx)
			e.Frame(ops)
		}
	}
}

// Quit asks the window to close, ending Run (the appliance's service
// manager sends SIGTERM; ctx cancellation must reach the window loop).
// Safe before the window exists. The Invalidate matters: Perform queues a
// callback that only runs when the event loop wakes, and an idle panel
// draws nothing — one forced frame flushes the queued close.
func (a *App) Quit() {
	a.mu.Lock()
	w := a.win
	a.mu.Unlock()
	if w != nil {
		w.Invalidate()
		w.Perform(system.ActionClose)
	}
}

// invalidate wakes the window if one is attached. Async completions use
// this instead of a.wake() directly: harnesses render without a window,
// and a nil func there must be a no-op, not a panic on another
// goroutine (learned the hard way on the Device tab).
func (a *App) invalidate() {
	if a.wake != nil {
		a.wake()
	}
}

// spin keeps the device-probe and network-read spinners turning and the
// Log tab fresh: a faster wake loop that fires ONLY while enumeration or
// a network read is in flight, or the log ring changed since the last
// frame, so an idle panel stays fully quiet and a busy one repaints at
// ~16 fps (issue #66, #69).
func (a *App) spin(done <-chan struct{}) {
	t := time.NewTicker(60 * time.Millisecond)
	defer t.Stop()
	logSeen := a.ctrl.LogSeq()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			if seq := a.ctrl.LogSeq(); seq != logSeen {
				logSeen = seq
				a.invalidate()
				continue
			}
			if a.ctrl.DevicesBusy() || a.ctrl.NetworkBusy() {
				a.invalidate()
			}
		}
	}
}

func (a *App) tick(done <-chan struct{}) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			a.ctrl.Tick(time.Now())
		}
	}
}

// render paints exactly one screen from one Snapshot. Screens keep no
// domain state between frames; the widget-state struct only reuses
// clickables and caches.
//
// The window itself must be painted every frame, here and nowhere else:
// Gio's surface is transparent where unpainted, and compositors show
// that as white. Two Gio v0.10 traps made the whole panel white on real
// hardware while every headless test stayed green: nothing ever filled
// the window (th.Bg is only the widget palette), and paint.ColorOp.Add
// alone records paint *content* without drawing — the draw is a separate
// PaintOp, so solid fills must use paint.Fill/FillShape. The pixel test
// in render_pixels_test.go renders a real GPU frame and fails if either
// trap returns.
func (a *App) render(th *material.Theme, st *panelState, gtx layout.Context) {
	snap := a.ctrl.Snapshot()
	screen := func(gtx layout.Context) layout.Dimensions {
		// Settings screen edge (issue #94): leaving clears the flag so
		// the next open re-enters at the root item list, never on a
		// stale section page.
		if !snap.SettingsOpen {
			st.settingsWasOpen = false
		}
		switch {
		case snap.SettingsOpen:
			if !st.settingsWasOpen {
				st.settingsWasOpen = true
				st.settings.page = pageSettingsRoot
			}
			a.layoutSettings(th, st, gtx, snap)
		case snap.Screen == app.ScreenWorking:
			a.layoutWorking(th, st, gtx, snap)
		case snap.Screen == app.ScreenCheck:
			a.layoutCheck(th, st, gtx, snap)
		case snap.Screen == app.ScreenSent:
			a.layoutSent(th, st, gtx, snap)
		default:
			a.layoutReady(th, st, gtx, snap)
		}
		return layout.Dimensions{}
	}
	// Fill the whole window before anything else: paint at the root with
	// the frame's Max constraints (the surface size), then lay the screen
	// on top.
	paintWindowBackground(gtx)
	screen(gtx)
}

// paintWindowBackground paints the bg token over the frame's full extent.
// It is the whole of the window-background contract (see render), so the
// pixel test can exercise it without a window.
func paintWindowBackground(gtx layout.Context) {
	fill := clip.RRect{Rect: image.Rectangle{Max: gtx.Constraints.Max}}.
		Push(gtx.Ops)
	paint.Fill(gtx.Ops, T.bg)
	fill.Pop()
}

// panelState is the widget state reused across frames.
type panelState struct {
	ready    readyState
	working  workingState
	check    checkState
	sent     widget.Clickable
	settings settingsState
	// settingsWasOpen tracks the Settings screen edge so the gear always
	// reopens at the root list (issue #94): deeper nav never hides
	// behind a reopen.
	settingsWasOpen bool
	thumbs          *thumbCache
}

func newPanelState() *panelState {
	st := &panelState{thumbs: newThumbCache(24)}
	st.settings.page = pageSettingsRoot // the root item list (issue #94)
	return st
}

type readyState struct {
	dest, gear, scan, abort, queue widget.Clickable
	sides, pages                   chipBar
	profPick                       widget.Clickable
	profDD                         dropdownState // the Profile popup (issue #67)

	destPicker pickerState
	queueSheet struct {
		open bool
		back widget.Clickable
		list queueListState
	}
}

type workingState struct {
	confirm, alternate, abort widget.Clickable
}

type checkState struct {
	add, discard, send widget.Clickable
	remove             []*widget.Clickable
	// strip: horizontal wheel/arrow scroller (no drag claim; see
	// scrollArea's doc in settings.go).
	strip stripScroll
}

// stripScroll carries the Check strip's drag-free scroll state: wheel
// (either axis: a mouse wheel scrolls Y over a horizontal strip) plus
// the ◀▶ page buttons.
type stripScroll struct {
	offX, contentW int
	tag            *scrollArea
	left, right    widget.Clickable
}

// pickerState is a full-screen single-column choice list (Ready destination
// and profile pickers: "tap to pick, not a form").
type pickerState struct {
	open   bool
	items  []*widget.Clickable
	cancel widget.Clickable
}
