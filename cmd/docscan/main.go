// Command docscan is the document scan panel: it drives the scanner,
// processes the pages, and sends one PDF per job to a destination.
//
// On the appliance it runs fullscreen under cage; in development it runs
// as an ordinary window (spec § Decisions). The headless --once mode is
// issue #19.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/app"
	"github.com/metalsp0rk/pi-docscan/internal/config"
	"github.com/metalsp0rk/pi-docscan/internal/jobs"
	"github.com/metalsp0rk/pi-docscan/internal/ui"
)

// version is stamped by the build (spec § Build and install).
var version = "dev"

const (
	defaultConfig = "/etc/docscan/config.yaml"
	devConfig     = "docscan.yaml"
	queueInterval = time.Minute
)

func main() {
	os.Exit(run())
}

func run() int {
	var (
		cfgPath    = flag.String("config", "", "config file ($DOCSCAN_CONFIG, else "+defaultConfig+", else "+devConfig+" in the working directory)")
		fontDir    = flag.String("fonts", "", "directory containing the panel font (development override)")
		fullscreen = flag.Bool("fullscreen", true, "run the panel fullscreen (disable for a dev window)")
		showVer    = flag.Bool("version", false, "print version and exit")
		once       = flag.Bool("once", false, "headless: run one job and exit (integration hook; see -images)")
		images     = flag.String("images", "", "with --once: directory of page images (png/jpg); empty uses a fixture page")
		profileSel = flag.String("profile", "", "with --once: profile name (default: ui.default_profile)")
		destSel    = flag.String("dest", "", "with --once: destination name (default: ui.default_destination)")
		onceTMO    = flag.Duration("once-timeout", 0, "with --once: bound on the whole run (0 = default 10m; raise on emulated hardware)")
	)
	flag.Parse()

	if *showVer {
		fmt.Println("docscan", version)
		return 0
	}

	fileLog := logger()
	// The Log tab's ring (issue #66) rides the SAME sink every
	// subsystem already uses — one feed point, and the view never
	// writes (its renders cannot loop the log back into itself).
	logbuf := app.NewLogBuf()
	logf := func(level, msg string) {
		fileLog(level, msg)
		logbuf.Add(level, msg)
	}
	path := *cfgPath
	if path == "" {
		path = os.Getenv("DOCSCAN_CONFIG") // spec § Configuration: --config or DOCSCAN_CONFIG
	}
	if path == "" {
		path = defaultConfig
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			if _, err := os.Stat(devConfig); err == nil {
				path = devConfig
			}
		}
	}

	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "docscan: config:", err)
		return 1
	}

	// Startup checks (spec § Configuration): fatal problems stop before the
	// window opens; degraded and warnings are logged and carried.
	checks := config.DefaultChecks()
	checks.HasDevice = hasDevice
	checks.HasNetworkTool = hasNetworkTool
	results := checks.Run(cfg)
	log := func(level, format string, args ...any) {
		logf(level, fmt.Sprintf(format, args...))
	}
	for _, c := range config.WarningChecks(results) {
		log("warning", "startup check %s: %s", c.Name, c.Message)
	}
	for _, c := range config.DegradedChecks(results) {
		log("warning", "startup degraded %s: %s", c.Name, c.Message)
	}
	if fatal := config.FatalChecks(results); len(fatal) > 0 {
		for _, c := range fatal {
			fmt.Fprintf(os.Stderr, "docscan: startup check %s: %s\n", c.Name, c.Message)
		}
		return 1
	}

	store, err := jobs.Open(cfg.State.DB)
	if err != nil {
		fmt.Fprintln(os.Stderr, "docscan: state:", err)
		return 1
	}
	defer store.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// --once swaps the hardware for fixtures: the capturer reads a
	// directory of images (or generates one page), everything downstream —
	// controller, spool, store, pipeline, delivery — is the real thing
	// (spec § Code shape → Tests).
	captureFor := captureFactory(cfg, logf)
	scannerInfo := func() app.ScannerInfo { return discover(cfg, ctx) }
	if *once {
		captureFor = onceCaptureFactory(*images, logf)
		scannerInfo = func() app.ScannerInfo {
			return app.ScannerInfo{Available: true, Name: "fixture", State: app.ScannerReady}
		}
	}

	deps := app.Deps{
		Store:           store,
		LogBuf:          logbuf,
		CaptureFor:      captureFor,
		Processor:       &pipelineProcessor{cfg: cfg, logf: logf},
		Deliverer:       &deliverer{logf: logf},
		Discover:        func(ctx context.Context) app.ScannerInfo { return discover(cfg, ctx) },
		DiscoverDevices: discoverDevices(cfg),
		RestartServices: restartServices(logf),
		SelectDeviceFn: func(_ context.Context, name string) error {
			logf("info", "device selected: "+name)
			return nil
		},
		Profiles:     store,
		TestDest:     testDestination,
		OCRAvailable: ocrAvailable,
		Now:          time.Now,
		Log:          logf,
	}
	// The Network tab (issue #69) is wired ONLY when its switch is on: an
	// appliance that never asked for Wi-Fi control never learns to shell
	// out to nmcli, and the controller's network entry points stay
	// honest refusals. --once never opens the tab, so it never calls
	// them either.
	if cfg.Network.Control {
		netw := buildNetworkDeps(cfg, logf)
		deps.NetworkStatus = netw.status
		deps.NetworkAPs = netw.aps
		deps.NetworkSaved = netw.saved
		deps.NetworkSetRadio = netw.radio
		deps.NetworkConnect = netw.connect
		deps.NetworkDisconnect = netw.disconnect
	}
	ctrl, err := app.New(cfg, deps)
	if err != nil {
		fmt.Fprintln(os.Stderr, "docscan:", err)
		return 1
	}
	if err := ctrl.Start(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "docscan: startup recovery:", err)
		return 1
	}
	ctrl.SetScanner(scannerInfo())
	// Seed the Device tab's cache once, asynchronously (issue #58
	// responsiveness): the tab reads memory, never scanimage.
	ctrl.RequestDeviceRefresh(ctx)

	if *once {
		return runOnce(ctx, ctrl, store, onceOptions{
			Profile: *profileSel,
			Dest:    *destSel,
			Timeout: *onceTMO,
			Logf:    logf,
		})
	}

	// The queue driver: due jobs deliver on their own clock (spec § Jobs
	// and spool); the panel only reflects the count. --once exits with its
	// own job's outcome and leaves any queue to the next service start.
	go func() {
		t := time.NewTicker(queueInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				ctrl.ProcessQueue(ctx, now)
			}
		}
	}()

	// Seed the Network tab's cache once, asynchronously (issue #69): the
	// tab reads memory, never nmcli, so the first frame already says
	// whether Wi-Fi control works here. --once has returned by now, so
	// the headless hook never pays for the reads.
	if cfg.Network.Control {
		ctrl.RequestNetworkRefresh(ctx)
	}

	panel := ui.New(cfg, ctrl)
	// SIGTERM/Ctrl-C must reach the window loop: cancellation closes the
	// window, Run returns, and deferred cleanup (store) runs.
	go func() {
		<-ctx.Done()
		panel.Quit()
	}()
	if err := panel.Run(ctx, ui.Options{FontDir: *fontDir, Fullscreen: *fullscreen}); err != nil {
		fmt.Fprintln(os.Stderr, "docscan:", err)
		return 1
	}
	return 0
}

// logger writes the stable-code log lines the spec promises (codes live in
// logs, never on the panel). stderr is collected by the service manager.
func logger() func(level, msg string) {
	return func(level, msg string) {
		fmt.Fprintf(os.Stderr, "docscan %s %s\n", level, msg)
	}
}
