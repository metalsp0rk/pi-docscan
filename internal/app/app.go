// Package app is the screen state machine: it decides which screen is
// showing and what pressing Scan means. It imports no Gio and reaches the
// rest of the system only through interfaces for capture, stages, and
// upload (spec § How a scan runs); the panel renders Snapshot and forwards
// gestures back as the exported methods.
package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/config"
	"github.com/metalsp0rk/pi-docscan/internal/dest"
	"github.com/metalsp0rk/pi-docscan/internal/jobs"
	"github.com/metalsp0rk/pi-docscan/internal/scan"
	"github.com/metalsp0rk/pi-docscan/internal/spool"
)

// Screen is the scan-path screen the panel shows (spec § The panel: four
// screens; Settings is a gear on Ready, not a fifth mode — modeled here as
// a flag, not a Screen value).
type Screen int

const (
	ScreenReady Screen = iota
	ScreenWorking
	ScreenCheck
	ScreenSent
)

// Busy is what the Working screen is doing (spec § How a scan runs keeps
// Uploading off the four panel screens; the Working screen carries it).
type Busy int

const (
	BusyNone Busy = iota
	BusyScanning
	BusyAppending // Check → "add another sheet" → Working for one sheet
	BusySending   // Check → Send: processing stages, then upload
)

// Panel sentences from spec § Errors the person sees and § Working. They
// are stable copy; the panel renders them verbatim.
const (
	SentenceScanNotInstalled = "Scanning is not installed."
	SentenceNoScanner        = "No scanner found. Check the cable."
	// SentenceScannerConfigure is what the Ready status strip says while
	// the scanner is unavailable: one actionable sentence, in the
	// owner's words, pointing at the place that can fix it.
	SentenceScannerConfigure = "Scanner not ready — configure in Settings."
	SentenceScannerBusy      = "Scanner is in use."
	SentenceScanFailed       = "The scan failed. Try again."
	SentenceAssembleFailed   = "The document could not be assembled."
	SentenceSent             = "Sent."
	SentenceQueued           = "Saved on this device. It will send when it can."
	SentenceFeederEmpty      = "Put the pages in the feeder."
	SentenceFlatbedFlip      = "Turn this sheet over."
	SentenceFlatbedAddMore   = "Add another sheet"
	SentenceTurnStackOver    = "Turn the stack over, keep the same order, and put it back."
)

// Prompt is the single prompt + single confirmation the Working screen
// shows (spec § The panel → Working).
type Prompt struct {
	Kind scan.PromptKind
	Text string
}

// ScannerInfo is the discovered scanner state for the Ready/Settings
// screens: name when found, reason line when not.
type ScannerInfo struct {
	Available bool
	Name      string
	Reason    string // panel sentence when unavailable ("Scanning is not installed." / …)
	State     ScannerState
}

// ScannerState is the Device tab's honest three-word status (issue #58):
// the scanner answers ("Ready"), nothing is there ("Not ready"), or the
// attempt itself failed ("Error"). Unknown shows before the first probe.
type ScannerState int

const (
	ScannerUnknown ScannerState = iota
	ScannerReady
	ScannerNotReady
	ScannerError
)

// StatusLine is the panel word for the state.
func (st ScannerState) StatusLine() string {
	switch st {
	case ScannerReady:
		return "Ready"
	case ScannerNotReady:
		return "Not ready"
	case ScannerError:
		return "Error"
	default:
		return "Unknown"
	}
}

// TriState carries a stage mark: on, off, or the tool is unavailable.
type TriState int

const (
	StageOff TriState = iota
	StageOn
	StageUnavailable
)

// StageMarks are the active profile's stage marks (spec § Ready).
type StageMarks struct {
	Deskew, Sharpen, Text TriState
}

// CheckPage is one spooled page in reading order.
type CheckPage struct {
	Number int    // 1-based
	Path   string // spool path
}

// Snapshot is everything the panel renders. It is a value; callers own it.
type Snapshot struct {
	Screen       Screen
	SettingsOpen bool

	Destinations []string // panel names, config order
	Destination  string   // selected
	Profiles     []string // profile display names, display order
	ProfileID    string   // active profile's stable ID
	Profile      string   // active profile's display name
	Sides        scan.Side
	Pages        scan.PagesIntent
	Marks        StageMarks
	Scanner      ScannerInfo
	ScanEnabled  bool
	ScanReason   string // why Scan is disabled (one line), "" when enabled
	QueueCount   int

	Busy   Busy
	Prompt *Prompt // non-nil only while the capture waits on the person

	// ProgressPages is how many pages have reached the spool while Busy
	// (Working). The panel speaks in pages, not driver percentages (spec §
	// The panel → Working); zero simply means nothing has landed yet.
	ProgressPages int

	CheckPages []CheckPage
	Skipped    []string // stages that did not run for this job (Check marks)

	SentLine   string
	SentSticky bool      // a non-retryable failure waits for a tap
	SentUntil  time.Time // auto return for the retryable/success path

	ErrLine string // one-line error shown on Ready until the next action
}

// JobStore is the controller's view of the SQLite queue (satisfied by
// *jobs.Store). Every state write happens before the transition it guards
// (spec § How a scan runs).
type JobStore interface {
	CreateJob(ctx context.Context, spec jobs.Spec) (jobs.Job, error)
	Get(ctx context.Context, id string) (jobs.Job, error)
	SetState(ctx context.Context, id string, state jobs.State) (jobs.Job, error)
	SetPageCount(ctx context.Context, id string, pages int) error
	FinishJob(ctx context.Context, id string, finalState jobs.State) (jobs.Job, error)
	SetPaperlessTaskID(ctx context.Context, id, taskID string) error
	PaperlessTaskID(ctx context.Context, id string) (string, error)
	MarkRetry(ctx context.Context, id string, now time.Time) (jobs.Job, error)
	DueJobs(ctx context.Context, now time.Time) ([]jobs.Job, error)
	QueuedJobs(ctx context.Context) ([]jobs.Job, error)
	QueueCount(ctx context.Context) (int, error)
	RecoverStartup(ctx context.Context, now time.Time) (jobs.Recovery, error)
}

// Capturer runs one document-level scan (satisfied by *scan.Capture).
type Capturer interface {
	Scan(ctx context.Context, req scan.ScanRequest, prompt scan.PromptHandler) (*scan.Result, error)
}

// Processor runs the post-capture stages (deskew, sharpen, PDF assembly,
// OCR) and writes {spoolDir}/document.pdf. It returns the names of stages
// that did not run (spec: a skipped stage never fails the job). The request
// carries the controller's resolved values — profile edits made in Settings
// this session take effect on the very next send.
type Processor interface {
	Process(ctx context.Context, req ProcessRequest) (skipped []string, err error)
}

// ProcessRequest is everything the pipeline needs, resolved by the
// controller from the job and the live profile copies.
type ProcessRequest struct {
	SpoolDir    string
	Pages       []string // spool page paths in reading order
	Profile     string
	Resolution  int
	Deskew      bool
	Sharpen     bool
	OCR         config.OCRMode // profile/pipeline value; "auto" resolves downstream
	OCRLanguage string
	DestType    string // from the job's frozen snapshot (auto-OCR rule)
}

// Deliverer sends the finished PDF. It returns dest-classified errors:
// dest.IsQueue true means queue the job; anything else is terminal.
// saveTaskID stores a paperless task id the moment it exists (idempotency).
type Deliverer interface {
	Send(ctx context.Context, job jobs.Job, pdfPath string, saveTaskID func(string)) error
}

// Deps wires the controller to the outside. All functions are called with
// no controller lock held.
type Deps struct {
	Store JobStore
	// CaptureFor returns a capturer rooted at the spool dir; jobID may be a
	// nested path (job id + "/append-N") so "add another sheet" captures
	// into its own subtree before the merge.
	CaptureFor func(spoolDir, jobID string) Capturer
	Processor  Processor
	Deliverer  Deliverer
	// Discover re-probes the scanner (Settings rescan). May be nil.
	Discover func(ctx context.Context) ScannerInfo
	// TestDest checks one destination reaches its host (Settings test).
	// May be nil.
	TestDest func(ctx context.Context, d config.Destination) error
	// OCRAvailable reports tesseract presence (stage marks: text shows
	// unavailable without it). Nil means available.
	OCRAvailable func() bool
	// Profiles persists panel-managed profiles (issue #58). Nil means
	// profile edits live only for the session.
	Profiles ProfileStore
	// DiscoverDevices enumerates attached scanners (Device tab list).
	// May be nil (the Device tab then shows only the configured device).
	DiscoverDevices func(ctx context.Context) []DeviceInfo
	// SelectDevice applies a device choice to the live capture wiring
	// (and persists it where the deployment wants). May be nil.
	SelectDeviceFn func(ctx context.Context, name string) error
	// RestartServices restarts the configured scanner services (Device
	// tab). May be nil.
	RestartServices func(ctx context.Context, services []string) []ServiceOutcome
	// --- Network tab (issue #69) -------------------------------------
	// All six are optional and nil-safe: cmd/docscan wires none of them
	// while network.control is off, so every network entry point stays
	// honest with nothing wired. Errors they return are app
	// NetworkErrors (ErrNetworkUnavailable and friends); cmd/docscan's
	// wiring maps the nmcli taxonomy onto them.

	// NetworkStatus composes the panel's network reading WITHOUT the
	// access-point list. Returning a partial NetworkInfo alongside the
	// error is expected and honest: whatever the probe did read rides
	// along and the tab shows it.
	NetworkStatus func(ctx context.Context) (NetworkInfo, error)
	// NetworkAPs lists visible access points; rescan forces a fresh
	// radio scan instead of NM's cache. The list is RAW: the Saved
	// fields belong to the controller's join and any value sent here is
	// replaced.
	NetworkAPs func(ctx context.Context, rescan bool) ([]NetworkAP, error)
	// NetworkSaved answers the saved Wi-Fi connections as NAME → UUID.
	// nmcli's access-point rows carry no UUID, so without this dep the
	// panel can still show a network as saved but can never address it.
	NetworkSaved func(ctx context.Context) map[string]string
	// NetworkSetRadio flips the Wi-Fi radio switch.
	NetworkSetRadio func(ctx context.Context, on bool) error
	// NetworkConnect activates the connection with this UUID.
	NetworkConnect func(ctx context.Context, uuid string) error
	// NetworkDisconnect deactivates the connection with this UUID; the
	// controller resolves the active one so the UI never handles UUIDs.
	NetworkDisconnect func(ctx context.Context, uuid string) error
	Now               func() time.Time
	Log               func(level, msg string)
	// LogBuf is the in-memory ring the Log tab reads (issue #66).
	// cmd wires it at the logging sink; nil disables the tab's data.
	LogBuf *LogBuf
	Notify func() // wakes the panel to re-render; may be called from any goroutine
}

// Controller is the screen state machine. Exported methods are safe from
// any goroutine.
type Controller struct {
	mu sync.Mutex

	cfg    *config.Config
	deps   Deps
	prof   map[string]*config.Profile // runtime-editable copies, keyed by profile ID
	profs  []string                   // profile IDs, display order
	labels map[string]string          // profile ID → display name
	origin map[string]string          // profile ID → "panel" or "yaml:<name>"
	dests  []string                   // destination names, config order

	screen       Screen
	settingsOpen bool
	destName     string
	profID       string // active profile (ID; issue #58 keys profiles by UUID)
	sides        scan.Side
	pagesIntent  scan.PagesIntent
	scanner      ScannerInfo
	devices      devicesCache // Device tab list, fed async (issue #58 responsiveness)
	network      networkCache // Network tab view, fed async (issue #69)
	queueCount   int
	errLine      string

	job    *activeJob
	prompt *promptWait
	cancel chan struct{} // closed to cancel the in-flight scan
	busy   Busy

	sent     sentState
	now      func() time.Time
	queueRun bool       // a queue pass is running
	queueMu  sync.Mutex // guards queueRun; queue IO never blocks the panel

	// The panel wake hook, separate from c.mu so notify() cannot deadlock
	// when a caller holds it (SetNotify lands after New, from the UI).
	notifyMu sync.Mutex
	notifyFn func()
}

type activeJob struct {
	id        string
	spoolDir  string
	pages     []string
	skipped   []string
	pdfPath   string
	appendSeq int
}

type promptWait struct {
	kind scan.PromptKind
	ch   chan scan.PromptAction
}

type sentState struct {
	line   string
	sticky bool
	until  time.Time
}

// New builds the controller. Selections default to ui.default_profile /
// ui.default_destination when present, else the first of the list. cfg is
// owned by the controller from here (runtime copies of profiles).
func New(cfg *config.Config, deps Deps) (*Controller, error) {
	if cfg == nil || deps.Store == nil || deps.CaptureFor == nil || deps.Processor == nil || deps.Deliverer == nil {
		return nil, errors.New("app: New requires cfg and all Deps services")
	}
	if len(cfg.Profiles) == 0 || len(cfg.Destinations) == 0 {
		return nil, errors.New("app: config has no profiles or destinations")
	}
	c := &Controller{cfg: cfg, deps: deps, prof: map[string]*config.Profile{},
		labels: map[string]string{}, origin: map[string]string{}}
	c.notifyFn = deps.Notify
	for i := range cfg.Profiles {
		p := cfg.Profiles[i]
		if p.ID == "" {
			p.ID = newProfileID()
		}
		if c.prof[p.ID] != nil {
			p.ID = newProfileID() // duplicate explicit ids in YAML: never collide
		}
		c.prof[p.ID] = &p
		c.labels[p.ID] = p.Name
		c.origin[p.ID] = "yaml:" + p.Name
		c.profs = append(c.profs, p.ID)
	}
	for _, d := range cfg.Destinations {
		c.dests = append(c.dests, d.Name)
	}
	c.destName = pickDefault(c.dests, cfg.UI.DefaultDestination)
	c.profID = c.pickDefaultProfile(cfg.UI.DefaultProfile)
	if err := c.applyStoredProfiles(context.Background()); err != nil {
		return nil, err
	}
	c.now = deps.Now
	if c.now == nil {
		c.now = time.Now
	}
	return c, nil
}

// pickDefaultProfile maps the configured default (a display name) to a
// profile ID; unknown names fall back to the first profile.
func (c *Controller) pickDefaultProfile(want string) string {
	for _, id := range c.profs {
		if c.labels[id] == want {
			return id
		}
	}
	return c.profs[0]
}

func pickDefault(names []string, want string) string {
	for _, n := range names {
		if n == want {
			return n
		}
	}
	return names[0]
}

// Start runs startup recovery (a job mid-upload with no task id is
// re-queued; one with a task id resumes polling — spec § Jobs and spool)
// and primes the queue count.
func (c *Controller) Start(ctx context.Context) error {
	rec, err := c.deps.Store.RecoverStartup(ctx, c.now())
	if err != nil {
		return err
	}
	for _, j := range append(append([]jobs.Job{}, rec.ReQueued...), rec.ResumePolling...) {
		c.logf("info", "startup: job %s re-queued (was %s)", short(j.ID), j.State)
	}
	c.refreshQueue(ctx)
	return nil
}

// SetScanner updates the discovered scanner (startup checks and Settings
// rescan funnel here). A caller that leaves State zero gets the honest
// derivation from Available; "Unknown" then only ever means "never probed".
// A named device is part of being available: Available without a Name is
// normalized to Not ready here, so no caller can paint "None" as "Ready"
// or unlatch Scan (issue #58 owner report).
func (c *Controller) SetScanner(info ScannerInfo) {
	if info.Available && info.Name == "" {
		info.Available = false
		if info.State == ScannerReady || info.State == ScannerUnknown {
			info.State = ScannerNotReady
		}
		if info.Reason == "" {
			info.Reason = SentenceScannerConfigure
		}
	}
	if info.State == ScannerUnknown {
		if info.Available {
			info.State = ScannerReady
		} else {
			info.State = ScannerNotReady
		}
	}
	c.mu.Lock()
	c.scanner = info
	c.mu.Unlock()
	c.notify()
}

// --- Ready selections ---------------------------------------------------

// SelectDestination picks a destination by panel name (Ready tap).
func (c *Controller) SelectDestination(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !contains(c.dests, name) {
		return fmt.Errorf("app: unknown destination %q", name)
	}
	c.destName = name
	c.notify()
	return nil
}

// SelectProfile activates a profile by ID or display name (Ready tap,
// Profiles-tab Apply). Unknown profiles are refused, never guessed.
func (c *Controller) SelectProfile(idOrName string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.resolveProfile(idOrName)
	if !ok {
		return fmt.Errorf("app: unknown profile %q", idOrName)
	}
	c.profID = id
	c.notify()
	return nil
}

// SetSides sets One side / Both sides (always available; hardware duplex
// is only an optimization — spec § The panel → Ready).
func (c *Controller) SetSides(s scan.Side) {
	c.mu.Lock()
	c.sides = s
	c.mu.Unlock()
	c.notify()
}

// SetPages sets One page / Whole stack.
func (c *Controller) SetPages(p scan.PagesIntent) {
	c.mu.Lock()
	c.pagesIntent = p
	c.mu.Unlock()
	c.notify()
}

// --- Scan flow ----------------------------------------------------------

// PressScan starts a job: the row is created (state captured) with the
// selected destination copied onto it as a frozen snapshot, so a later
// config edit cannot redirect this job (spec § Destinations). Capture runs
// in a goroutine; the panel shows Working.
func (c *Controller) PressScan(ctx context.Context) error {
	c.mu.Lock()
	if c.screen != ScreenReady || c.settingsOpen {
		c.mu.Unlock()
		return errors.New("app: Scan only from Ready")
	}
	if !c.scanner.Available {
		// The latch: no scan without a scanner, however the tap
		// arrived (the UI also renders Scan inert; this is the door,
		// that is the sign).
		reason := c.scanner.Reason
		if reason == "" {
			reason = SentenceScannerConfigure
		}
		c.mu.Unlock()
		return errors.New(reason)
	}
	profile := c.profile()
	req := scan.ScanRequest{
		Device:           c.scanner.Name,
		Side:             c.sides,
		Pages:            c.pagesIntent,
		PageSize:         profile.PageSize,
		Mode:             profile.Mode,
		Resolution:       profile.Resolution,
		ADFReversesStack: c.cfg.Scanner.ADFReversesStack,
		SkipBlankPages:   c.skipBlank(profile),
		Timeout:          c.cfg.Scanner.Timeout,
	}
	if profile.Source != nil {
		// The pinned source (issue #75); the scan layer checks it
		// against the live device — never silently falls back.
		req.Source = *profile.Source
	}
	if profile.PageSize == "photo" && profile.WidthMm != nil && profile.HeightMm != nil {
		req.WidthMm, req.HeightMm = *profile.WidthMm, *profile.HeightMm
	}
	d, err := c.destinationLocked()
	if err != nil {
		c.mu.Unlock()
		return err
	}
	snap, err := d.Snapshot()
	if err != nil {
		c.mu.Unlock()
		return err
	}
	spec := jobs.Spec{
		Profile:             profile.Name,
		DestinationName:     d.Name,
		DestinationSnapshot: snap,
		PageCount:           0,
		CreatedAt:           c.now(),
	}
	job, err := c.deps.Store.CreateJob(ctx, spec)
	if err != nil {
		c.mu.Unlock()
		return err
	}
	aj := &activeJob{id: job.ID, spoolDir: spool.Root(c.cfg.Spool.Dir, job.ID)}
	req.JobID = job.ID
	c.job = aj
	c.screen = ScreenWorking
	c.busy = BusyScanning
	c.errLine = ""
	c.cancel = make(chan struct{})
	cancelCh := c.cancel
	c.mu.Unlock()
	c.notify()

	go c.runScan(ctx, cancelCh, aj, req)
	return nil
}

func (c *Controller) runScan(ctx context.Context, cancelCh chan struct{}, aj *activeJob, req scan.ScanRequest) {
	scanCtx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		select {
		case <-cancelCh:
			stop()
		case <-scanCtx.Done():
		}
	}()

	res, err := c.deps.CaptureFor(c.cfg.Spool.Dir, aj.id).Scan(scanCtx, req, c.promptHandler())

	c.mu.Lock()
	if c.job != aj || c.screen != ScreenWorking {
		c.mu.Unlock() // superseded (cancel completed some other way)
		return
	}
	c.prompt = nil
	c.cancel = nil
	switch {
	case err == nil:
		aj.pages = res.Pages
		c.acceptPagesLocked(aj)
		c.screen = ScreenCheck
		c.busy = BusyNone
	case isCancelled(err) || scanCtx.Err() != nil:
		if res != nil && len(res.Pages) > 0 {
			// Cancel keeps accepted pages and goes to Check (spec).
			aj.pages = res.Pages
			c.acceptPagesLocked(aj)
			c.screen = ScreenCheck
			c.busy = BusyNone
		} else {
			// No pages: Ready and no job left behind.
			c.finishJobLocked(aj, jobs.Discarded)
			c.removeSpoolLocked(aj)
			c.job = nil
			c.screen = ScreenReady
			c.busy = BusyNone
		}
	default:
		// A hardware or driver failure is not the person's choice: the
		// job fails (jobs.CanTransition allows captured → failed). The
		// spool survives: failed and queued files are kept for
		// inspection (spec § Jobs and spool); only a discard deletes.
		c.logf("error", "scan_failed: job %s: %v", short(aj.id), err)
		c.finishJobLocked(aj, jobs.Failed)
		c.job = nil
		c.screen = ScreenReady
		c.busy = BusyNone
		c.errLine = SentenceScanFailed
	}
	c.mu.Unlock()
	c.notify()
}

// acceptPagesLocked records the accepted page count in SQLite before any
// later transition that matters after power loss.
func (c *Controller) acceptPagesLocked(aj *activeJob) {
	ctx := contextOf(c)
	if err := c.deps.Store.SetPageCount(ctx, aj.id, len(aj.pages)); err != nil {
		c.logf("warning", "set page count job %s: %v", short(aj.id), err)
	}
}

// CancelScan stops the current scanimage process (via context cancel in
// the capture layer). Accepted pages survive; see runScan.
func (c *Controller) CancelScan() {
	c.mu.Lock()
	if c.cancel != nil {
		close(c.cancel)
		c.cancel = nil // idempotent: the run sees cancellation once
	}
	c.mu.Unlock()
}

// ResolvePrompt answers the current Working prompt from a panel tap.
func (c *Controller) ResolvePrompt(action scan.PromptAction) {
	c.mu.Lock()
	p := c.prompt
	if p != nil {
		c.prompt = nil
	}
	c.mu.Unlock()
	if p != nil {
		p.ch <- action
	}
}

func (c *Controller) promptHandler() scan.PromptHandler {
	return func(ctx context.Context, kind scan.PromptKind) (scan.PromptAction, error) {
		w := &promptWait{kind: kind, ch: make(chan scan.PromptAction, 1)}
		c.mu.Lock()
		c.prompt = w
		c.mu.Unlock()
		c.notify()
		select {
		case a := <-w.ch:
			return a, nil
		case <-ctx.Done():
			return scan.Cancel, ctx.Err()
		}
	}
}

// --- Check screen -------------------------------------------------------

// RemovePage drops one Check page and renumbers the rest so the spool
// stays a contiguous 001..NNN set.
func (c *Controller) RemovePage(number int) error {
	c.mu.Lock()
	if c.screen != ScreenCheck || c.job == nil {
		c.mu.Unlock()
		return errors.New("app: RemovePage only from Check")
	}
	aj := c.job
	pagesDir := filepath.Join(aj.spoolDir, "pages")
	c.mu.Unlock()

	paths, err := spool.ListPages(aj.spoolDir)
	if err != nil {
		return err
	}
	kept := make([][]byte, 0, len(paths))
	for i, p := range paths {
		if i == number-1 {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		kept = append(kept, b)
	}
	if len(kept) == 0 {
		// Removing the last page discards the job (Check has no empty state).
		c.mu.Lock()
		c.finishJobLocked(aj, jobs.Discarded)
		c.removeSpoolLocked(aj)
		c.job = nil
		c.screen = ScreenReady
		c.mu.Unlock()
		c.notify()
		return nil
	}
	for i, b := range kept {
		if err := spool.WritePage(aj.spoolDir, i+1, b); err != nil {
			return err
		}
	}
	for i := len(kept) + 1; i <= len(paths); i++ {
		if err := os.Remove(filepath.Join(pagesDir, fmt.Sprintf("%03d.png", i))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	c.mu.Lock()
	aj.pages = relPaths(aj.spoolDir, kept, len(kept))
	c.deps.Store.SetPageCount(contextOf(c), aj.id, len(aj.pages))
	c.mu.Unlock()
	c.notify()
	return nil
}

// AddSheet returns to Working for exactly one sheet (current sides,
// This-page capture), merges the new pages onto the Check set, and comes
// back to Check (spec § The panel → Check).
func (c *Controller) AddSheet(ctx context.Context) error {
	c.mu.Lock()
	if c.screen != ScreenCheck || c.job == nil {
		c.mu.Unlock()
		return errors.New("app: AddSheet only from Check")
	}
	if !c.scanner.Available {
		reason := c.scanner.Reason
		c.mu.Unlock()
		return errors.New(reason)
	}
	aj := c.job
	profile := c.profile()
	aj.appendSeq++
	appendID := fmt.Sprintf("%s/append-%d", aj.id, aj.appendSeq)
	req := scan.ScanRequest{
		JobID:            appendID,
		Device:           c.scanner.Name,
		Side:             c.sides,
		Pages:            scan.ThisPage,
		PageSize:         profile.PageSize,
		Mode:             profile.Mode,
		Resolution:       profile.Resolution,
		ADFReversesStack: c.cfg.Scanner.ADFReversesStack,
		SkipBlankPages:   c.skipBlank(profile),
		Timeout:          c.cfg.Scanner.Timeout,
	}
	if profile.Source != nil {
		// The pinned source (issue #75); the scan layer checks it
		// against the live device — never silently falls back.
		req.Source = *profile.Source
	}
	if profile.PageSize == "photo" && profile.WidthMm != nil && profile.HeightMm != nil {
		req.WidthMm, req.HeightMm = *profile.WidthMm, *profile.HeightMm
	}
	c.screen = ScreenWorking
	c.busy = BusyAppending
	c.cancel = make(chan struct{})
	cancelCh := c.cancel
	c.mu.Unlock()
	c.notify()

	go c.runAppend(ctx, cancelCh, aj, appendID, req)
	return nil
}

func (c *Controller) runAppend(ctx context.Context, cancelCh chan struct{}, aj *activeJob, appendID string, req scan.ScanRequest) {
	scanCtx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		select {
		case <-cancelCh:
			stop()
		case <-scanCtx.Done():
		}
	}()

	res, err := c.deps.CaptureFor(c.cfg.Spool.Dir, appendID).Scan(scanCtx, req, c.promptHandler())
	appendDir := spool.Root(c.cfg.Spool.Dir, appendID)
	defer os.RemoveAll(appendDir)

	c.mu.Lock()
	if c.job != aj || c.screen != ScreenWorking {
		c.mu.Unlock()
		return
	}
	c.prompt = nil
	c.cancel = nil
	if err == nil && res != nil && len(res.Pages) > 0 {
		c.mergeAppendLocked(aj, res.Pages, len(aj.pages))
	}
	c.mu.Unlock()
	// The merge copied the bytes; remove the append subtree before
	// publishing the merged set, so nothing ever observes merged pages
	// while the subtree still exists (notify ran first and the deferred
	// cleanup lost that race on CI).
	os.RemoveAll(appendDir)

	c.mu.Lock()
	if c.job == aj && c.screen == ScreenWorking {
		// Cancel or an empty sheet: back to Check exactly as it was.
		c.screen = ScreenCheck
		c.busy = BusyNone
	}
	c.mu.Unlock()
	c.notify()
}

// mergeAppendLocked rewrites the contiguous pages/ set: canonical pages
// stay 001..N, appended pages become N+1.. (reading order).
func (c *Controller) mergeAppendLocked(aj *activeJob, appended []string, base int) {
	pagesDir := filepath.Join(aj.spoolDir, "pages")
	// Rebuild the whole set from disk: canonical first, then appended.
	var all [][]byte
	canonical, err := spool.ListPages(aj.spoolDir)
	if err == nil {
		for i, p := range canonical {
			if i >= base {
				break
			}
			if b, err := os.ReadFile(p); err == nil {
				all = append(all, b)
			}
		}
	}
	for _, p := range appended {
		if b, err := os.ReadFile(p); err == nil {
			all = append(all, b)
		}
	}
	final := make([]string, 0, len(all))
	for i, b := range all {
		if err := spool.WritePage(aj.spoolDir, i+1, b); err == nil {
			final = append(final, filepath.Join(pagesDir, fmt.Sprintf("%03d.png", i+1)))
		}
	}
	// Trim stragglers beyond the new count.
	if paths, err := spool.ListPages(aj.spoolDir); err == nil && len(paths) > len(final) {
		for _, p := range paths[len(final):] {
			os.Remove(p)
		}
	}
	aj.pages = final
	c.deps.Store.SetPageCount(contextOf(c), aj.id, len(final))
}

// DiscardJob is the Check screen's discard: terminal state, spool removed,
// Ready (spec: "discarded is the person's choice").
func (c *Controller) DiscardJob() error {
	c.mu.Lock()
	if c.job == nil || (c.screen != ScreenCheck && c.screen != ScreenWorking) {
		c.mu.Unlock()
		return errors.New("app: DiscardJob only from Check or Working")
	}
	aj := c.job
	c.finishJobLocked(aj, jobs.Discarded)
	c.removeSpoolLocked(aj)
	c.job = nil
	c.prompt = nil
	if c.cancel != nil {
		close(c.cancel)
		c.cancel = nil
	}
	c.screen = ScreenReady
	c.busy = BusyNone
	c.mu.Unlock()
	c.notify()
	return nil
}

// --- Send ---------------------------------------------------------------

// Send runs the pipeline and upload for the Check job (spec § How a scan
// runs: processing → ready → uploading → uploaded/queued/failed, SQLite
// written before each step). The panel shows Working (BusySending), then
// Sent.
func (c *Controller) Send(ctx context.Context) error {
	c.mu.Lock()
	if c.screen != ScreenCheck || c.job == nil {
		c.mu.Unlock()
		return errors.New("app: Send only from Check")
	}
	aj := c.job
	c.screen = ScreenWorking
	c.busy = BusySending
	c.mu.Unlock()
	c.notify()
	go c.runSend(ctx, aj)
	return nil
}

func (c *Controller) runSend(ctx context.Context, aj *activeJob) {
	store := c.deps.Store

	job, err := store.SetState(ctx, aj.id, jobs.Processing)
	if err != nil {
		c.sendFailed(aj, SentenceAssembleFailed, err)
		return
	}
	skipped, err := c.deps.Processor.Process(ctx, c.processRequest(job, aj))
	for _, name := range skipped {
		c.logf("warning", "stage_skipped: job %s: %s", short(aj.id), name)
	}
	if err != nil {
		c.logf("error", "assemble_failed: job %s: %v", short(aj.id), err)
		c.sendFailed(aj, SentenceAssembleFailed, err)
		return
	}
	aj.pdfPath = filepath.Join(aj.spoolDir, "document.pdf")
	if _, err := os.Stat(aj.pdfPath); err != nil {
		c.sendFailed(aj, SentenceAssembleFailed, err)
		return
	}
	if _, err := store.SetState(ctx, aj.id, jobs.Ready); err != nil {
		c.sendFailed(aj, SentenceAssembleFailed, err)
		return
	}
	if _, err := store.SetState(ctx, aj.id, jobs.Uploading); err != nil {
		c.sendFailed(aj, SentenceAssembleFailed, err)
		return
	}

	setTask := func(taskID string) {
		if err := store.SetPaperlessTaskID(ctx, aj.id, taskID); err != nil {
			c.logf("warning", "store task id job %s: %v", short(aj.id), err)
		}
	}
	err = c.deps.Deliverer.Send(ctx, job, aj.pdfPath, setTask)
	switch {
	case err == nil:
		if _, ferr := store.FinishJob(ctx, aj.id, jobs.Uploaded); ferr != nil {
			c.logf("error", "finish uploaded job %s: %v", short(aj.id), ferr)
		}
		c.arriveSent(aj, SentenceSent, false)
	case dest.IsQueue(err):
		// queued replaces uploading; retry backoff is the store's (spec).
		if _, merr := store.MarkRetry(ctx, aj.id, c.now()); merr != nil {
			c.logf("error", "mark retry job %s: %v", short(aj.id), merr)
		}
		c.refreshQueue(ctx)
		c.arriveSent(aj, SentenceQueued, false)
	default:
		c.logf("error", "upload_rejected: job %s: %v", short(aj.id), err)
		if _, ferr := store.FinishJob(ctx, aj.id, jobs.Failed); ferr != nil {
			c.logf("error", "finish failed job %s: %v", short(aj.id), ferr)
		}
		c.arriveSent(aj, dest.ReasonFor(err), true)
	}
}

func (c *Controller) sendFailed(aj *activeJob, line string, cause error) {
	if _, err := c.deps.Store.FinishJob(contextOf(c), aj.id, jobs.Failed); err != nil {
		c.logf("warning", "finish job %s: %v", short(aj.id), err)
	}
	c.logf("error", "%s: job %s: %v", "assemble_failed", short(aj.id), cause)
	c.arriveSent(aj, line, true)
}

// arriveSent parks a finished job on the Sent screen. The job leaves the
// active set here: Sent is already past the job's point of care.
func (c *Controller) arriveSent(aj *activeJob, line string, sticky bool) {
	c.mu.Lock()
	if c.job != aj || c.busy != BusySending {
		c.mu.Unlock() // superseded
		return
	}
	c.job = nil
	c.screen = ScreenSent
	c.busy = BusyNone
	c.sent = sentState{line: line, sticky: sticky, until: c.now().Add(c.cfg.UI.ReturnHomeAfter)}
	c.mu.Unlock()
	c.notify()
}

// AckSent dismisses the Sent screen (auto-return timer or the person's
// tap on a sticky failure).
func (c *Controller) AckSent() {
	c.mu.Lock()
	if c.screen != ScreenSent {
		c.mu.Unlock()
		return
	}
	c.screen = ScreenReady
	c.sent = sentState{}
	c.mu.Unlock()
	c.notify()
}

// Tick advances time-based panel behavior: the Sent screen auto-returns
// after ui.return_home_after unless it is sticky. Call on a timer.
func (c *Controller) Tick(now time.Time) {
	c.mu.Lock()
	changed := false
	if c.screen == ScreenSent && !c.sent.sticky && !c.sent.until.IsZero() && !now.Before(c.sent.until) {
		c.screen = ScreenReady
		c.sent = sentState{}
		changed = true
	}
	c.mu.Unlock()
	if changed {
		c.notify()
	}
}

// ActiveJobID is the in-flight scan-path job id, or "" when the panel is
// between jobs. Useful for logs and diagnostics; the panel never needs it.
func (c *Controller) ActiveJobID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.job == nil {
		return ""
	}
	return c.job.id
}

// --- Snapshot -----------------------------------------------------------

// Snapshot returns the full panel state (value copy).
func (c *Controller) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := Snapshot{
		Screen:       c.screen,
		SettingsOpen: c.settingsOpen,
		Destinations: append([]string(nil), c.dests...),
		Destination:  c.destName,
		Profiles:     c.profileLabels(),
		ProfileID:    c.profID,
		Profile:      c.labels[c.profID],
		Sides:        c.sides,
		Pages:        c.pagesIntent,
		Scanner:      c.scanner,
		QueueCount:   c.queueCount,
		Busy:         c.busy,
		ErrLine:      c.errLine,
	}
	s.ScanEnabled = c.scanner.Available && c.screen == ScreenReady
	if !c.scanner.Available {
		s.ScanReason = c.scanner.Reason
		if s.ScanReason == "" {
			s.ScanReason = SentenceScannerConfigure
		}
	}
	if c.prompt != nil {
		s.Prompt = &Prompt{Kind: c.prompt.kind, Text: promptText(c.prompt.kind)}
	}
	if c.job != nil && (c.busy == BusyScanning || c.busy == BusyAppending) {
		// Pages already on disk are true progress; the duplex-feeder
		// staging keeps pages/ empty until the merge and honestly shows 0.
		if paths, err := spool.ListPages(c.job.spoolDir); err == nil {
			s.ProgressPages = len(paths)
		}
		if c.busy == BusyAppending {
			s.ProgressPages = len(c.job.pages)
			if paths, err := spool.ListPages(spool.Root(c.cfg.Spool.Dir,
				fmt.Sprintf("%s/append-%d", c.job.id, c.job.appendSeq))); err == nil {
				s.ProgressPages += len(paths)
			}
		}
	}
	if c.screen == ScreenCheck && c.job != nil {
		for i, p := range c.job.pages {
			s.CheckPages = append(s.CheckPages, CheckPage{Number: i + 1, Path: p})
		}
		s.Skipped = append([]string(nil), c.job.skipped...)
		s.Marks = c.marksLocked()
	}
	if c.screen == ScreenReady {
		s.Marks = c.marksLocked()
	}
	if c.screen == ScreenSent {
		s.SentLine = c.sent.line
		s.SentSticky = c.sent.sticky
		s.SentUntil = c.sent.until
	}
	return s
}

func promptText(kind scan.PromptKind) string {
	switch kind {
	case scan.PromptFeederEmpty:
		return SentenceFeederEmpty
	case scan.PromptFlatbedFlip:
		return SentenceFlatbedFlip
	case scan.PromptFlatbedAddAnother:
		return SentenceFlatbedAddMore
	case scan.PromptFeederTurnOverStack:
		return SentenceTurnStackOver
	}
	return ""
}

// marksLocked computes the active profile's stage marks with effective
// values (profile override, else pipeline default — spec § Configuration)
// and availability (text is unavailable without tesseract).
func (c *Controller) marksLocked() StageMarks {
	p := c.profile()
	m := StageMarks{}
	m.Deskew = tri(c.flagOr(p.Deskew, c.cfg.Pipeline.Deskew))
	m.Sharpen = tri(c.flagOr(p.Sharpen, c.cfg.Pipeline.Sharpen))
	if !c.ocrAvailable() {
		m.Text = StageUnavailable
		return m
	}
	switch c.modeOr(p.OCR, c.cfg.Pipeline.OCR) {
	case config.OCROn:
		m.Text = StageOn
	case config.OCROff:
		m.Text = StageOff
	default: // auto: off for paperless, on for file/SFTP (spec § Local OCR)
		m.Text = tri(c.autoOCR())
	}
	return m
}

func tri(on bool) TriState {
	if on {
		return StageOn
	}
	return StageOff
}

// autoOCR: auto means off for paperless, on for file/sftp when tesseract
// exists (spec § Local OCR defaults to auto — resolved with the SELECTED
// destination, not the job's).
func (c *Controller) autoOCR() bool {
	if !c.ocrAvailable() {
		return false
	}
	for _, d := range c.cfg.Destinations {
		if d.Name == c.destName {
			return d.Type != config.DestinationPaperless
		}
	}
	return false
}

// --- helpers -------------------------------------------------------------

func (c *Controller) profile() *config.Profile { return c.prof[c.profID] }

// profileByName resolves the FIRST profile whose display name matches
// (job rows store names; names are display-only since issue #58).
func (c *Controller) profileByName(name string) *config.Profile {
	id, ok := c.resolveProfile(name)
	if !ok {
		return nil
	}
	return c.prof[id]
}

func (c *Controller) flagOr(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

func (c *Controller) modeOr(v *config.OCRMode, def config.OCRMode) config.OCRMode {
	if v == nil {
		return def
	}
	return *v
}

func (c *Controller) skipBlank(p *config.Profile) bool {
	if p.SkipBlankPages != nil {
		return *p.SkipBlankPages
	}
	return c.cfg.Pipeline.SkipBlankPages
}

func (c *Controller) resolution(profileName string) int {
	if p := c.profileByName(profileName); p != nil && p.Resolution > 0 {
		return p.Resolution
	}
	return 300
}

// processRequest resolves one job's stage settings from the live profile
// copies (Settings edits included) and the job's frozen destination
// snapshot (the auto-OCR rule reads the destination the job was pressed
// for, not today's selection).
func (c *Controller) processRequest(job jobs.Job, aj *activeJob) ProcessRequest {
	c.mu.Lock()
	p := c.profileByName(job.Profile)
	if p == nil {
		p = c.profile()
	}
	req := ProcessRequest{
		SpoolDir:    aj.spoolDir,
		Pages:       append([]string(nil), aj.pages...),
		Profile:     job.Profile,
		Resolution:  c.resolution(job.Profile),
		Deskew:      c.flagOr(p.Deskew, c.cfg.Pipeline.Deskew),
		Sharpen:     c.flagOr(p.Sharpen, c.cfg.Pipeline.Sharpen),
		OCR:         c.modeOr(p.OCR, c.cfg.Pipeline.OCR),
		OCRLanguage: c.cfg.Pipeline.OCRLanguage,
	}
	c.mu.Unlock()
	if sd, err := config.ParseDestinationSnapshot(job.DestinationSnapshot); err == nil {
		req.DestType = string(sd.Type)
	} else {
		c.logf("warning", "snapshot parse job %s: %v", short(job.ID), err)
	}
	return req
}

// ocrAvailable resolves the nil-means-available convention.
func (c *Controller) ocrAvailable() bool {
	return c.deps.OCRAvailable == nil || c.deps.OCRAvailable()
}

func (c *Controller) destinationLocked() (config.Destination, error) {
	for _, d := range c.cfg.Destinations {
		if d.Name == c.destName {
			return d, nil
		}
	}
	return config.Destination{}, fmt.Errorf("app: destination %q vanished", c.destName)
}

func (c *Controller) finishJobLocked(aj *activeJob, state jobs.State) {
	if _, err := c.deps.Store.FinishJob(contextOf(c), aj.id, state); err != nil {
		c.logf("warning", "finish %s job %s: %v", state, short(aj.id), err)
	}
}

func (c *Controller) removeSpoolLocked(aj *activeJob) {
	if err := spool.Remove(aj.spoolDir); err != nil {
		c.logf("warning", "remove spool %s: %v", aj.spoolDir, err)
	}
}

func (c *Controller) refreshQueue(ctx context.Context) {
	n, err := c.deps.Store.QueueCount(ctx)
	if err != nil {
		c.logf("warning", "queue count: %v", err)
		return
	}
	c.mu.Lock()
	c.queueCount = n
	c.mu.Unlock()
	c.notify()
}

func (c *Controller) logf(level, format string, args ...any) {
	if c.deps.Log != nil {
		c.deps.Log(level, fmt.Sprintf(format, args...))
	}
}

// LogLines is the Log tab's read (issue #66): the whole ring window,
// newest first, debug hidden unless floor is "debug". Cache-only: it
// copies the ring under its own lock and never blocks a writer. The
// cap IS the ring size, so the tab's "last 500 lines" sentence is
// literally true.
func (c *Controller) LogLines(floor string) []LogEntry {
	if c.deps.LogBuf == nil {
		return nil
	}
	return c.deps.LogBuf.Snapshot(floor, logRingSize)
}

// LogDropped counts lines the caps refused (overflow + rate cap) —
// the tab shows this honestly instead of pretending the window is all.
func (c *Controller) LogDropped() int64 {
	if c.deps.LogBuf == nil {
		return 0
	}
	return c.deps.LogBuf.Dropped()
}

// LogSeq bumps on every log change; the panel wakes frames on a diff
// (issue #66) and stays quiet otherwise.
func (c *Controller) LogSeq() int64 {
	if c.deps.LogBuf == nil {
		return 0
	}
	return c.deps.LogBuf.Seq()
}

// ClearLog empties the in-memory ring (Log tab's Clear). The service
// journal keeps everything; this only clears the panel's window.
func (c *Controller) ClearLog() int {
	if c.deps.LogBuf == nil {
		return 0
	}
	n := c.deps.LogBuf.Clear()
	c.notify()
	// Worth a journal line, and ONLY a journal line: the ui.log
	// category is filtered out of the ring (issue #66), so this can
	// never loop through the tab that shows it.
	c.logf("info", "%s cleared the in-memory log window (%d lines)", LogUICategory, n)
	return n
}

func (c *Controller) notify() {
	c.notifyMu.Lock()
	fn := c.notifyFn
	c.notifyMu.Unlock()
	if fn != nil {
		fn()
	}
}

// SetNotify installs (or replaces) the wake function the panel registers
// once its window exists. It is called after every state change, from any
// goroutine; the previous function is dropped. The wake hook lives behind
// its own mutex so notify() is safe to call while holding c.mu.
func (c *Controller) SetNotify(fn func()) {
	c.notifyMu.Lock()
	c.notifyFn = fn
	c.notifyMu.Unlock()
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func isCancelled(err error) bool {
	return errors.Is(err, scan.ErrCancelled) || errors.Is(err, context.Canceled)
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// relPaths maps kept page bytes back to canonical spool paths (used after
// rewrites; the count drives numbering).
func relPaths(spoolDir string, _ [][]byte, n int) []string {
	pagesDir := filepath.Join(spoolDir, "pages")
	out := make([]string, n)
	for i := range out {
		out[i] = filepath.Join(pagesDir, fmt.Sprintf("%03d.png", i+1))
	}
	return out
}
