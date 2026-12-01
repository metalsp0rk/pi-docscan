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
	var (
		cfgPath    = flag.String("config", "", "config file ($DOCSCAN_CONFIG, else "+defaultConfig+", else "+devConfig+" in the working directory)")
		fontDir    = flag.String("fonts", "", "directory containing the panel font (development override)")
		fullscreen = flag.Bool("fullscreen", true, "run the panel fullscreen (disable for a dev window)")
		showVer    = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()

	if *showVer {
		fmt.Println("docscan", version)
		return
	}

	logf := logger()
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
		os.Exit(1)
	}

	// Startup checks (spec § Configuration): fatal problems stop before the
	// window opens; degraded and warnings are logged and carried.
	checks := config.DefaultChecks()
	checks.HasDevice = hasDevice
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
		os.Exit(1)
	}

	store, err := jobs.Open(cfg.State.DB)
	if err != nil {
		fmt.Fprintln(os.Stderr, "docscan: state:", err)
		os.Exit(1)
	}
	defer store.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	deps := app.Deps{
		Store:        store,
		CaptureFor:   captureFactory(cfg, logf),
		Processor:    &pipelineProcessor{cfg: cfg, logf: logf},
		Deliverer:    &deliverer{logf: logf},
		Discover:     func(ctx context.Context) app.ScannerInfo { return discover(cfg, ctx) },
		TestDest:     testDestination,
		OCRAvailable: ocrAvailable,
		Now:          time.Now,
		Log:          logf,
	}
	ctrl, err := app.New(cfg, deps)
	if err != nil {
		fmt.Fprintln(os.Stderr, "docscan:", err)
		os.Exit(1)
	}
	if err := ctrl.Start(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "docscan: startup recovery:", err)
		os.Exit(1)
	}
	ctrl.SetScanner(discover(cfg, ctx))

	// The queue driver: due jobs deliver on their own clock (spec § Jobs
	// and spool); the panel only reflects the count.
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

	panel := ui.New(cfg, ctrl)
	// SIGTERM/Ctrl-C must reach the window loop: cancellation closes the
	// window, Run returns, and deferred cleanup (store) runs.
	go func() {
		<-ctx.Done()
		panel.Quit()
	}()
	if err := panel.Run(ctx, ui.Options{FontDir: *fontDir, Fullscreen: *fullscreen}); err != nil {
		fmt.Fprintln(os.Stderr, "docscan:", err)
		os.Exit(1)
	}
}

// logger writes the stable-code log lines the spec promises (codes live in
// logs, never on the panel). stderr is collected by the service manager.
func logger() func(level, msg string) {
	return func(level, msg string) {
		fmt.Fprintf(os.Stderr, "docscan %s %s\n", level, msg)
	}
}
