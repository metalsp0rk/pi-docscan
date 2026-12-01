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
	if err == nil {
		return app.ScannerInfo{Available: true, Name: caps.Device}
	}
	reason := app.SentenceNoScanner
	if strings.Contains(err.Error(), "scanimage not found") {
		reason = app.SentenceScanNotInstalled
	}
	return app.ScannerInfo{Available: false, Reason: reason}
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
	sel := process.StageSelection{
		Resolution: req.Resolution,
		Deskew:     req.Deskew,
		Sharpen:    req.Sharpen,
		PDFTitle:   fmt.Sprintf("%s %s", req.Profile, time.Now().Format("2006-01-02")),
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
	case len(res.Pages) > 0:
		// Tesseract could not read the assembled PDF and OCR'd the page
		// images instead. v1 has no PDF merge stage to recombine those, so
		// the image PDF ships and the skip is recorded (follow-up issue).
		return in, errors.New("ocr fallback output cannot be merged in v1")
	default:
		return in, errors.New("ocr produced no output")
	}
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
