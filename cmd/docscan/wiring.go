package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/app"
	"github.com/metalsp0rk/pi-docscan/internal/config"
	"github.com/metalsp0rk/pi-docscan/internal/dest"
	"github.com/metalsp0rk/pi-docscan/internal/jobs"
	"github.com/metalsp0rk/pi-docscan/internal/network"
	"github.com/metalsp0rk/pi-docscan/internal/ocr"
	"github.com/metalsp0rk/pi-docscan/internal/process"
	"github.com/metalsp0rk/pi-docscan/internal/scan"
	"github.com/metalsp0rk/pi-docscan/internal/spool"
)

// Wiring: the concrete services the controller's interfaces need. The
// controller stays decoupled from exec/http/io (spec § Code shape); this
// file is where the system touches the operating system.

// --- scanner ---------------------------------------------------------------

func captureFactory(cfg *config.Config, logf func(level, msg string)) func(spoolDir, jobID string) app.Capturer {
	return func(spoolDir, jobID string) app.Capturer {
		return &scan.Capture{
			Runner:   scan.ExecRunner{},
			SpoolDir: spool.Root(spoolDir, jobID),
			Logger:   func(msg string) { logf("info", "scan: "+msg) },
		}
	}
}

func discover(cfg *config.Config, ctx context.Context) app.ScannerInfo {
	caps, err := scan.Discover(scan.ExecRunner{}, cfg.Scanner.Device, nil)
	if err == nil && caps.Device != "" {
		return app.ScannerInfo{Available: true, Name: caps.Device, State: app.ScannerReady}
	}
	if err == nil && caps.Device == "" {
		// The probe answered with NOTHING: there is no scanner to be
		// ready. "None" and "Ready" together is a lie the panel must
		// never tell (owner report; the lie also unlatched Scan).
		return app.ScannerInfo{Reason: app.SentenceScannerConfigure, State: app.ScannerNotReady}
	}
	if strings.Contains(err.Error(), "scanimage not found") {
		// The tool itself is missing: nothing to answer, not a failure
		// to ask. The Device tab shows "Not ready".
		return app.ScannerInfo{Reason: app.SentenceScanNotInstalled, State: app.ScannerNotReady}
	}
	// We asked and the attempt failed (device vanished, sane broke):
	// honestly "Error", not "there is no scanner".
	return app.ScannerInfo{Name: cfg.Scanner.Device, Reason: app.SentenceNoScanner, State: app.ScannerError}
}

// discoverDevices backs the Device tab list (scanimage -L).
func discoverDevices(cfg *config.Config) func(context.Context) []app.DeviceInfo {
	return func(context.Context) []app.DeviceInfo {
		devs, err := scan.ExecRunner{}.ListDevices()
		if err != nil {
			return nil
		}
		out := make([]app.DeviceInfo, 0, len(devs))
		for _, d := range devs {
			di := app.DeviceInfo{Name: d.Name, Label: d.Name}
			// Capabilities ride along with the name (issue #68): the
			// device object in the app cache is the UI's ONLY window
			// onto the hardware. -A can be slow or fail on a sick
			// device; nil caps mean "unknown", never "nothing".
			runner := scan.ExecRunner{}
			if caps, cErr := runner.Capabilities(d.Name); cErr == nil {
				di.Caps = deviceCaps(caps)
			}
			out = append(out, di)
		}
		return out
	}
}

// deviceCaps mirrors the driver's capability set into the panel's own
// vocabulary: lowercase keys, deduped ascending resolutions. Anything
// the panel has no word or geometry for is dropped here, honestly —
// the Capture dropdowns only ever offer what a scan can actually apply.
func deviceCaps(c *scan.Capabilities) *app.DeviceCaps {
	if c == nil {
		return nil
	}
	dc := &app.DeviceCaps{Feeder: c.Feeder, Duplex: c.Duplex}
	dc.Sources = append(dc.Sources, c.Sources...)
	seen := map[string]bool{}
	for _, m := range c.Modes {
		k := strings.ToLower(strings.TrimSpace(m))
		if k != "" && !seen[k] {
			seen[k] = true
			dc.Modes = append(dc.Modes, k)
		}
	}
	for _, v := range c.PageSizeValues {
		k := strings.ToLower(strings.TrimSpace(v))
		if k != "" && !seen[k] {
			seen[k] = true
			dc.PageSizes = append(dc.PageSizes, k)
		}
	}
	seenR := map[int]bool{}
	for _, r := range c.Resolutions {
		if r > 0 && !seenR[r] {
			seenR[r] = true
			dc.Resolutions = append(dc.Resolutions, r)
		}
	}
	sortInts(dc.Resolutions)
	return dc
}

func sortInts(xs []int) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j] < xs[j-1]; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}

// restartServices restarts each configured scanner service, preferring
// systemd and falling back to OpenRC (spec § Appliance supports both).
func restartServices(logf func(level, msg string)) func(context.Context, []string) []app.ServiceOutcome {
	return func(ctx context.Context, services []string) []app.ServiceOutcome {
		out := make([]app.ServiceOutcome, 0, len(services))
		for _, svc := range services {
			var err error
			if _, lookErr := exec.LookPath("systemctl"); lookErr == nil {
				err = exec.CommandContext(ctx, "systemctl", "restart", svc).Run()
			} else if _, lookErr := exec.LookPath("rc-service"); lookErr == nil {
				err = exec.CommandContext(ctx, "rc-service", svc, "restart").Run()
			} else {
				err = fmt.Errorf("no service manager found")
			}
			if err != nil {
				logf("warn", "service restart: "+svc+": "+err.Error())
				out = append(out, app.ServiceOutcome{Service: svc, Detail: "The restart failed."})
				continue
			}
			logf("info", "service restart: "+svc)
			out = append(out, app.ServiceOutcome{Service: svc, OK: true, Detail: "Restarted."})
		}
		return out
	}
}

func hasDevice() (bool, error) {
	devs, err := scan.ExecRunner{}.ListDevices()
	return len(devs) > 0, err
}

func ocrAvailable() bool {
	_, err := exec.LookPath("tesseract")
	return err == nil
}

// --- processing ------------------------------------------------------------

// sharpenAmount maps the config strength word to the driver amount
// (issue #60). Unknown or empty means the process default (0).
func sharpenAmount(strength string) float64 {
	if a, ok := config.SharpenAmounts[strength]; ok {
		return a
	}
	return 0
}

type pipelineProcessor struct {
	cfg  *config.Config
	logf func(level, msg string)
}

// Process decodes the spooled pages, runs the profile's stages (deskew →
// sharpen → pdf → optional text), and writes {spool}/document.pdf. A stage
// that cannot run is reported as skipped and never fails the job (spec §
// Processing).
func (p *pipelineProcessor) Process(ctx context.Context, req app.ProcessRequest) ([]string, error) {
	if len(req.Pages) == 0 {
		return nil, errors.New("wiring: no pages to assemble")
	}
	imgs := make([]*image.RGBA, 0, len(req.Pages))
	for _, path := range req.Pages {
		f, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("wiring: read page: %w", err)
		}
		src, err := png.Decode(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("wiring: decode page %s: %w", filepath.Base(path), err)
		}
		imgs = append(imgs, toRGBA(src))
	}

	log := func(msg string) { p.logf("info", "process: "+msg) }
	// Pipeline knobs (issue #60) are read LIVE: the panel's Pipeline
	// options mutate this same config object at runtime, and the next
	// job reflects them (restart re-reads YAML).
	sel := process.StageSelection{
		Resolution:       req.Resolution,
		Deskew:           req.Deskew,
		Sharpen:          req.Sharpen,
		PDFTitle:         fmt.Sprintf("%s %s", req.Profile, time.Now().Format("2006-01-02")),
		DeskewAngleRange: p.cfg.Pipeline.DeskewAngleRange,
		SharpenAmount:    sharpenAmount(p.cfg.Pipeline.SharpenStrength),
	}
	stages := process.SelectStages(sel, true, log)
	if mode := ocrMode(req.OCR); mode != ocr.ModeOff {
		opts := ocr.NewExecOptions(req.SpoolDir)
		opts.Mode = mode
		opts.DestType = req.DestType
		opts.Language = req.OCRLanguage
		opts.Logger = func(msg string) { p.logf("info", "ocr: "+msg) }
		stages = append(stages, &ocrStage{opts: opts})
	}

	res, err := (&process.Pipeline{Stages: stages, Logger: log}).Run(ctx, process.PageSet{
		Pages:      imgs,
		ImagePaths: req.Pages,
		Resolution: req.Resolution,
		Profile:    req.Profile,
		SpoolDir:   req.SpoolDir,
		JobID:      filepath.Base(req.SpoolDir),
	})
	if err != nil {
		return nil, err
	}
	if len(res.PageSet.PDF) == 0 {
		return skippedNames(res.Skipped), errors.New("wiring: pipeline produced no PDF")
	}
	if err := spool.WritePDF(req.SpoolDir, bytes.NewReader(res.PageSet.PDF)); err != nil {
		return skippedNames(res.Skipped), err
	}
	return skippedNames(res.Skipped), nil
}

func skippedNames(sk []process.SkippedStage) []string {
	out := make([]string, 0, len(sk))
	for _, s := range sk {
		out = append(out, s.Name)
	}
	return out
}

func toRGBA(src image.Image) *image.RGBA {
	if rgba, ok := src.(*image.RGBA); ok {
		return rgba
	}
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			out.Set(x, y, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return out
}

func ocrMode(m config.OCRMode) ocr.Mode {
	switch m {
	case config.OCROn:
		return ocr.ModeOn
	case config.OCROff:
		return ocr.ModeOff
	default:
		return ocr.ModeAuto
	}
}

// ocrStage adapts internal/ocr to one pipeline Stage (spec § Processing:
// OCR is the controller-side stage after pdf; "auto" resolves inside
// ocr.Apply against the destination type).
type ocrStage struct {
	opts ocr.Options
}

func (s *ocrStage) Name() string { return "text" }

func (s *ocrStage) Available() bool {
	if s.opts.LookPath == nil {
		return false
	}
	_, err := s.opts.LookPath()
	return err == nil
}

func (s *ocrStage) Apply(ctx context.Context, in process.PageSet) (process.PageSet, error) {
	var pagePNGs [][]byte
	for _, pg := range in.Pages {
		var buf bytes.Buffer
		if err := png.Encode(&buf, pg); err != nil {
			return in, fmt.Errorf("encode page for ocr: %w", err)
		}
		pagePNGs = append(pagePNGs, buf.Bytes())
	}
	res, err := ocr.Apply(ctx, ocr.PDFInput{PDF: in.PDF, Pages: pagePNGs}, s.opts)
	if err != nil {
		return in, err
	}
	switch {
	case res.Skipped:
		return in, fmt.Errorf("%s", res.Reason)
	case len(res.PDF) > 0:
		in.PDF = res.PDF
		return in, nil
	default:
		return in, errors.New("ocr produced no output")
	}
}

// --- network ---------------------------------------------------------------

// The Network tab (issue #69): the only place the panel talks to
// NetworkManager. The controller exposes plain data and its own error
// sentinels; this file adapts the nmcli client to them, exactly as the
// scanner services restart above adapts systemctl/rc-service. Every
// command the client runs is one of the pinned argv shapes the
// /etc/sudoers.d/docscan contract allows, so nothing free-form reaches
// argv, and Wi-Fi passwords never pass through docscan at all: a tap
// activates a connection NetworkManager already stores, by UUID.

// nmcliPath is the pinned binary the issue #69 contracts name. The client
// execs exactly this path, so the startup probe checks exactly it.
const nmcliPath = "/usr/bin/nmcli"

// hasNetworkTool answers the startup probe: are the binaries the Network
// tab needs present? nmcli is always required, sudo only when
// network.sudo asks for it. why names the missing tool so the degraded
// startup line tells the operator what to install (issue #69).
func hasNetworkTool(sudo bool) (nmcliOK bool, sudoOK bool, why string) {
	if _, err := exec.LookPath(nmcliPath); err != nil {
		return false, !sudo, "nmcli"
	}
	if !sudo {
		return true, true, ""
	}
	if _, err := exec.LookPath("sudo"); err != nil {
		return true, false, "sudo"
	}
	return true, true, ""
}

// networkDeps is the bundle of Network-tab closures app.Deps takes. cmd
// installs them only when network.control is on.
type networkDeps struct {
	status     func(context.Context) (app.NetworkInfo, error)
	aps        func(context.Context, bool) ([]app.NetworkAP, error)
	saved      func(context.Context) map[string]string
	radio      func(context.Context, bool) error
	connect    func(context.Context, string) error
	disconnect func(context.Context, string) error
}

// buildNetworkDeps wires the nmcli client to the controller's network
// callbacks. One client serves all six closures, built from
// network.NewExecOptions with sudo from network.sudo — the appliance runs
// every command through `sudo -n` under the narrow sudoers contract, a
// development box does not.
func buildNetworkDeps(cfg *config.Config, logf func(level, msg string)) networkDeps {
	client := network.NewClient(network.NewExecOptions(cfg.Network.Sudo))
	return newNetworkWiring(client, logf).deps()
}

// networkWiring adapts one client to the six callbacks. The split from
// buildNetworkDeps exists so a test can hand it a client whose Run is
// canned: composing NetworkInfo and mapping the taxonomy is logic, not an
// operating-system boundary.
type networkWiring struct {
	client *network.Client
	logf   func(level, msg string)
}

// newNetworkWiring binds the adapter to one client and one log sink.
func newNetworkWiring(client *network.Client, logf func(level, msg string)) *networkWiring {
	return &networkWiring{client: client, logf: logf}
}

// deps hands the six closures to cmd's Deps assembly.
func (w *networkWiring) deps() networkDeps {
	return networkDeps{
		status:     w.info,
		aps:        w.accessPoints,
		saved:      w.savedConnections,
		radio:      w.setRadio,
		connect:    w.connect,
		disconnect: w.disconnect,
	}
}

// info composes the panel's one-reading view of NetworkManager: what is
// installed, what is running, and what the wireless side is doing. Each
// step's partial answer rides along WITH its error, so the tab can show
// what is true ("nmcli is installed; the service is down") instead of
// throwing the reading away.
func (w *networkWiring) info(ctx context.Context) (app.NetworkInfo, error) {
	info := app.NetworkInfo{Available: w.client.Available(ctx), Radio: app.RadioUnknown}
	st, err := w.client.Status(ctx)
	info.NMRunning, info.State, info.Connectivity = st.Running, st.State, st.Connectivity
	if err != nil {
		return info, w.fail("status", err)
	}
	radio, err := w.client.Radio(ctx)
	if err != nil {
		return info, w.fail("radio", err)
	}
	info.Radio = radioWord(radio)
	devices, err := w.client.Devices(ctx)
	if err != nil {
		return info, w.fail("devices", err)
	}
	info.WirelessDevice, info.ActiveConnection = wirelessDevice(devices)
	conns, err := w.client.Connections(ctx)
	if err != nil {
		return info, w.fail("connections", err)
	}
	info.Connections = wifiConnectionNames(conns)
	return info, nil
}

// accessPoints mirrors nmcli's scan into the panel's rows. The Saved
// fields stay zero on purpose: filling them is the controller's join,
// which is the only place that holds the saved-connection table.
func (w *networkWiring) accessPoints(ctx context.Context, rescan bool) ([]app.NetworkAP, error) {
	aps, err := w.client.ListAPs(ctx, rescan)
	if err != nil {
		return nil, w.fail("wifi list", err)
	}
	out := make([]app.NetworkAP, 0, len(aps))
	for _, ap := range aps {
		out = append(out, app.NetworkAP{
			SSID:     ap.SSID,
			BSSID:    ap.BSSID,
			Signal:   ap.Signal,
			Security: append([]string(nil), ap.Security...),
			Active:   ap.Active,
			InUse:    ap.InUse,
		})
	}
	return out, nil
}

// savedConnections answers the connections the panel may address as NAME
// → UUID. A failed read logs and answers empty rather than failing:
// NetworkStatus already reports a broken connection read, and an empty
// table makes the controller refuse to connect — the safe direction.
func (w *networkWiring) savedConnections(ctx context.Context) map[string]string {
	conns, err := w.client.Connections(ctx)
	if err != nil {
		w.logf("warn", "network: connections: "+err.Error())
		return nil
	}
	return savedConnectionUUIDs(conns)
}

// setRadio flips the Wi-Fi radio switch (the tab's toggle).
func (w *networkWiring) setRadio(ctx context.Context, on bool) error {
	if err := w.client.SetRadio(ctx, on); err != nil {
		return w.fail("radio set", err)
	}
	return nil
}

// connect activates a connection NetworkManager already stores. The UUID
// comes from the controller's own saved table, and the client's argv
// builder validates it again, so free-form text never enters argv.
func (w *networkWiring) connect(ctx context.Context, uuid string) error {
	if err := w.client.Connect(ctx, uuid); err != nil {
		return w.fail("connect", err)
	}
	return nil
}

// disconnect deactivates the connection the controller resolved; cmd never
// decides which one that was.
func (w *networkWiring) disconnect(ctx context.Context, uuid string) error {
	if err := w.client.Disconnect(ctx, uuid); err != nil {
		return w.fail("disconnect", err)
	}
	return nil
}

// fail is the taxonomy boundary in both directions: nmcli's own words —
// already folded to one capped line by the client — go to the log, and the
// panel gets the app sentinel for the code. Nothing is swallowed.
func (w *networkWiring) fail(op string, err error) error {
	w.logf("warn", "network: "+op+": "+err.Error())
	return networkSentinel(networkErrorCode(err))
}

// networkSentinel maps one nmcli taxonomy code onto the app-side sentinel
// the controller reports. Pure by design: it is the single place the two
// taxonomies meet, and a unit test covers it without touching a process.
// An unknown code lands in the generic bucket — the panel has a sentence
// for that, and "unknown" is not one.
func networkSentinel(code string) error {
	switch code {
	case app.NetworkCodeUnavailable:
		return app.ErrNetworkUnavailable
	case app.NetworkCodeNotRunning:
		return app.ErrNetworkNotRunning
	case app.NetworkCodeDenied:
		return app.ErrNetworkDenied
	case app.NetworkCodeNeedsSecrets:
		return app.ErrNetworkNeedsSecrets
	default:
		return app.ErrNetworkFailed
	}
}

// networkErrorCode reads the taxonomy code off a client error. Anything
// that is not a client error is still a failure and gets the generic
// code: a mapping hole must never turn into a silent success.
func networkErrorCode(err error) string {
	var ne *network.Error
	if !errors.As(err, &ne) {
		return app.NetworkCodeFailed
	}
	return ne.Code
}

// radioWord translates NM's radio state into the panel's word.
func radioWord(r network.RadioState) string {
	switch r {
	case network.RadioOn:
		return app.RadioOn
	case network.RadioOff:
		return app.RadioOff
	default:
		return app.RadioUnknown
	}
}

// isWifiType recognizes a wireless row in either vocabulary nmcli
// prints: the device-status short word ("wifi") and the connection
// setting name ("802-11-wireless", which `connection show` prints).
func isWifiType(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "wifi", "802-11-wireless":
		return true
	}
	return false
}

// wirelessDevice picks the first Wi-Fi device — the panel controls one
// radio, not a switch — and the connection attached to it.
func wirelessDevice(devices []network.Device) (name string, active string) {
	for _, d := range devices {
		if isWifiType(d.Type) {
			return d.Interface, d.Connection
		}
	}
	return "", ""
}

// wifiConnectionNames lists the saved Wi-Fi connection names in NM's
// order. An unnamed row is dropped: the panel has nothing to show or
// match for it.
func wifiConnectionNames(conns []network.Connection) []string {
	var out []string
	for _, c := range conns {
		if isWifiType(c.Type) && c.Name != "" {
			out = append(out, c.Name)
		}
	}
	return out
}

// savedConnectionUUIDs maps saved Wi-Fi connection names to their UUIDs,
// the only identifier nmcli will activate a connection by. A row without
// a UUID is left out rather than carried as addressable.
func savedConnectionUUIDs(conns []network.Connection) map[string]string {
	out := make(map[string]string, len(conns))
	for _, c := range conns {
		if isWifiType(c.Type) && c.Name != "" && c.UUID != "" {
			out[c.Name] = c.UUID
		}
	}
	return out
}

// --- delivery --------------------------------------------------------------

type deliverer struct {
	logf func(level, msg string)
}

// Send routes the finished PDF by the job's frozen destination snapshot:
// a config edit after the press cannot redirect the document (spec §
// Destinations). Errors keep their dest classification; anything unlisted
// fails closed with ReasonFor's generic sentence.
func (d *deliverer) Send(ctx context.Context, job jobs.Job, pdfPath string, saveTaskID func(string)) error {
	snap, err := config.ParseDestinationSnapshot(job.DestinationSnapshot)
	if err != nil {
		return fmt.Errorf("wiring: destination snapshot: %w", err)
	}
	dctx := dest.Context{When: time.Now(), Profile: job.Profile, JobID: job.ID}

	switch snap.Type {
	case config.DestinationPaperless:
		title := snap.Title
		if title == "" {
			title = config.DefaultTitleTemplate
		}
		tpl, err := dest.ParseTemplate(dest.TemplateTitle, title)
		if err != nil {
			return dest.NewTerminalError("The document could not be sent.", err)
		}
		p := dest.PaperlessDelivery{
			BaseURL:             snap.BaseURL,
			Template:            tpl,
			Ctx:                 dctx,
			Tags:                snap.Tags,
			Correspondent:       snap.Correspondent,
			DocumentType:        snap.DocumentType,
			StoragePath:         snap.StoragePath,
			ArchiveSerialNumber: snap.ArchiveSerialNumber,
			CustomFields:        snap.CustomFields,
			TLSInsecure:         snap.TLSInsecure,
		}
		// Post first, save the task id the moment it exists, then poll: a
		// crash between never re-posts on retry (spec § Destinations →
		// paperless).
		taskID := job.PaperlessTaskID
		if taskID == "" {
			taskID, err = p.Post(ctx, pdfPath)
			if err != nil {
				return err
			}
			saveTaskID(taskID)
		}
		return p.Poll(ctx, taskID)

	case config.DestinationPath:
		tpl, err := dest.ParseTemplate(dest.TemplatePath, snap.Path)
		if err != nil {
			return dest.NewTerminalError("The document could not be sent.", err)
		}
		return dest.SendPath(ctx, dest.PathDelivery{Template: tpl, Ctx: dctx, RequireMount: snap.RequireMount}, pdfPath)

	case config.DestinationSFTP:
		tpl, err := dest.ParseTemplate(dest.TemplatePath, snap.Path)
		if err != nil {
			return dest.NewTerminalError("The document could not be sent.", err)
		}
		s := dest.SFTPDelivery{
			Template:      tpl,
			Ctx:           dctx,
			Host:          snap.Host,
			Port:          snap.Port,
			User:          snap.User,
			KeyPath:       snap.KeyPath,
			PasswordEnv:   snap.PasswordEnv,
			PassphraseEnv: snap.PassphraseEnv,
			KnownHosts:    snap.KnownHosts,
		}
		return dest.SendSFTP(ctx, s, pdfPath)

	default:
		return dest.NewTerminalError("The document could not be sent.",
			fmt.Errorf("wiring: unknown destination type %q", snap.Type))
	}
}

// testDestination answers "does the host respond" (spec § Settings). Any
// HTTP response counts as an answer, including an authentication refusal:
// the question is reachability, not credentials. No secret is sent beyond
// what normal delivery would send, and nothing sensitive is logged.
func testDestination(ctx context.Context, d config.Destination) error {
	switch d.Type {
	case config.DestinationPaperless:
		client := &http.Client{Timeout: 6 * time.Second}
		if d.TLSInsecure {
			client.Transport = &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- lab opt-in already warned at startup
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.BaseURL+"/api/", nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	case config.DestinationSFTP:
		return config.DefaultProbeTCP(d.Host, d.Port, 6*time.Second)
	default:
		return nil
	}
}
