package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

const validConfigYAML = `
display:
  width: 1280
  height: 720
scanner:
  device: auto
  timeout: 90s
  adf_reverses_stack: true
pipeline:
  deskew: true
  sharpen: false
  ocr: auto
  ocr_language: eng
  skip_blank_pages: false
profiles:
  - name: Letter
    page_size: letter
    mode: gray
    resolution: 300
  - name: Photo
    page_size: photo
    mode: color
    resolution: 300
    width_mm: 152.4
    height_mm: 101.6
destinations:
  - name: Paperless
    type: paperless
    base_url: https://paperless.example
    tags: [4, 9]
    correspondent: 3
  - name: Archive
    type: sftp
    host: files.example
    port: 22
    user: scans
    password_env: DOCSCAN_SFTP_ARCHIVE_PASSWORD
    path: /incoming/{date}/{name}
  - name: Share
    type: path
    path: /mnt/scans/{date}/{name}
spool:
  dir: /var/spool/docscan
  retain_after_success: 12h
ui:
  default_profile: Letter
  default_destination: Paperless
  return_home_after: 3s
state:
  db: /var/lib/docscan/state.db
`

func TestLoadValid(t *testing.T) {
	path := writeConfig(t, validConfigYAML)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Display.Width != 1280 || cfg.Display.Height != 720 {
		t.Errorf("display = %+v", cfg.Display)
	}
	if cfg.Scanner.Timeout != 90*time.Second {
		t.Errorf("scanner timeout = %v", cfg.Scanner.Timeout)
	}
	if !cfg.Scanner.ADFReversesStack {
		t.Error("adf_reverses_stack should be true")
	}
	if cfg.Pipeline.OCR != OCRAuto {
		t.Errorf("pipeline ocr = %q", cfg.Pipeline.OCR)
	}
	if cfg.Spool.RetainAfterSuccess != 12*time.Hour {
		t.Errorf("spool retain = %v", cfg.Spool.RetainAfterSuccess)
	}
	if cfg.UI.ReturnHomeAfter != 3*time.Second {
		t.Errorf("return_home_after = %v", cfg.UI.ReturnHomeAfter)
	}
	if len(cfg.Profiles) != 2 {
		t.Fatalf("profiles = %d", len(cfg.Profiles))
	}
	if cfg.Profiles[0].Resolution != 300 {
		t.Errorf("profile 0 resolution = %d", cfg.Profiles[0].Resolution)
	}
	if len(cfg.Destinations) != 3 {
		t.Fatalf("destinations = %d", len(cfg.Destinations))
	}
	if cfg.Destinations[0].BaseURL != "https://paperless.example" {
		t.Errorf("base_url = %q", cfg.Destinations[0].BaseURL)
	}
	if cfg.Destinations[0].Title != DefaultTitleTemplate {
		t.Errorf("title default = %q", cfg.Destinations[0].Title)
	}
	if cfg.Destinations[1].Port != 22 {
		t.Errorf("sftp port = %d", cfg.Destinations[1].Port)
	}
	if cfg.Destinations[1].PasswordEnv != "DOCSCAN_SFTP_ARCHIVE_PASSWORD" {
		t.Errorf("password_env = %q", cfg.Destinations[1].PasswordEnv)
	}
	if cfg.Destinations[1].KnownHosts != DefaultKnownHosts {
		t.Errorf("known_hosts default = %q", cfg.Destinations[1].KnownHosts)
	}
	if cfg.State.DB != "/var/lib/docscan/state.db" {
		t.Errorf("state db = %q", cfg.State.DB)
	}
}

func TestLoadDefaults(t *testing.T) {
	yaml := `
profiles:
  - name: Letter
    page_size: letter
    mode: gray
    resolution: 300
destinations:
  - name: Share
    type: path
    path: /mnt/scans/{date}/{name}
`
	path := writeConfig(t, yaml)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Display.Width != DefaultDisplayWidth || cfg.Display.Height != DefaultDisplayHeight {
		t.Errorf("display default = %+v", cfg.Display)
	}
	if cfg.Scanner.Device != "auto" || cfg.Scanner.Timeout != DefaultScanTimeout {
		t.Errorf("scanner defaults = %+v", cfg.Scanner)
	}
	if cfg.Pipeline.OCR != OCRAuto || cfg.Pipeline.OCRLanguage != DefaultOCRLanguage {
		t.Errorf("pipeline defaults = %+v", cfg.Pipeline)
	}
	if cfg.Spool.Dir != DefaultSpoolDir || cfg.Spool.RetainAfterSuccess != DefaultRetainAfterOK {
		t.Errorf("spool defaults = %+v", cfg.Spool)
	}
	if cfg.UI.ReturnHomeAfter != DefaultReturnHomeAfter {
		t.Errorf("return_home_after default = %v", cfg.UI.ReturnHomeAfter)
	}
	if cfg.State.DB != DefaultStateDB {
		t.Errorf("state default = %q", cfg.State.DB)
	}
	if cfg.Profiles[0].Deskew != nil {
		t.Error("profile should carry no deskew override")
	}
	if cfg.Destinations[0].Port != 0 {
		t.Errorf("path destination should not have a port: %d", cfg.Destinations[0].Port)
	}
}
