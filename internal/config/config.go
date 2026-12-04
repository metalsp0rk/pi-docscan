package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Defaults, from docs/specification.md.
const (
	DefaultPath            = "/etc/docscan/config.yaml"
	DefaultSpoolDir        = "/var/spool/docscan"
	DefaultStateDB         = "/var/lib/docscan/state.db"
	DefaultKnownHosts      = "/etc/docscan/known_hosts"
	DefaultPasswordEnv     = "DOCSCAN_SFTP_PASSWORD"
	DefaultTitleTemplate   = "{date} {profile}"
	DefaultOCRLanguage     = "eng"
	DefaultScanTimeout     = 120 * time.Second
	DefaultRetainAfterOK   = 24 * time.Hour
	DefaultReturnHomeAfter = 5 * time.Second
	DefaultDisplayWidth    = 800
	DefaultDisplayHeight   = 480
)

// OCRMode is the local-OCR control knob: on, off, or auto.
type OCRMode string

const (
	OCRAuto OCRMode = "auto"
	OCROn   OCRMode = "on"
	OCROff  OCRMode = "off"
)

// DestinationType is the set of supported upload destinations.
type DestinationType string

const (
	DestinationPaperless DestinationType = "paperless"
	DestinationSFTP      DestinationType = "sftp"
	DestinationPath      DestinationType = "path"
)

// Display is the panel geometry.
type Display struct {
	Width  int
	Height int
}

// Scanner describes the capture hardware and how it is driven.
type Scanner struct {
	Device           string
	Timeout          time.Duration
	ADFReversesStack bool
	// Services are the unit names the Device tab's "Service restart"
	// button restarts (systemctl or rc-service). Optional.
	Services []string
}

// Pipeline holds the defaults that profiles can override.
type Pipeline struct {
	Deskew         bool
	Sharpen        bool
	OCR            OCRMode
	OCRLanguage    string
	SkipBlankPages bool
	// Pipeline knobs (issue #60). Zero values mean the built-in
	// defaults (deskew range 10°, sharpen strength "default").
	DeskewAngleRange float64
	SharpenStrength  string
}

// Pipeline knob vocabularies (issue #60): the panel offers exactly
// these, YAML validation accepts exactly these, and the mapping to the
// driver's amount lives here so all three agree. "default" in
// SharpenAmounts is pinned to process.SharpenDefaultAmount by a test
// (the config layer must not import process).
var (
	DeskewRanges     = []float64{2, 5, 10, 15}
	SharpenStrengths = []string{"gentle", "default", "strong"}
	SharpenAmounts   = map[string]float64{"gentle": 0.2, "default": 0.35, "strong": 0.6}
)

// Profile is a named paper and processing preset. Nil fields inherit the
// matching pipeline default. ID is the stable key (issue #58): names are
// display-only and may repeat. YAML may carry an explicit id (a UUID);
// when absent the app assigns one on load and panel edits persist under
// it (spec § Settings → Profiles).
type Profile struct {
	ID             string
	Name           string
	PageSize       string
	Mode           string
	Resolution     int
	Deskew         *bool
	Sharpen        *bool
	OCR            *OCRMode
	OCRLanguage    *string
	SkipBlankPages *bool
	Source         *string  // pinned scan source (issue #75); nil = chosen per intent
	WidthMm        *float64 // photo only; set together
	HeightMm       *float64 // photo only; set together
}

// Destination is a single configured upload target. Which fields are set is
// determined by Type; the rest are never meaningful.
type Destination struct {
	Name string
	Type DestinationType

	// paperless
	BaseURL             string
	Tags                []int
	Correspondent       *int
	DocumentType        *int
	StoragePath         *int
	Title               string
	TLSInsecure         bool
	CustomFields        *string // raw JSON text
	ArchiveSerialNumber *uint32

	// sftp
	Host          string
	Port          int
	User          string
	KeyPath       string
	PasswordEnv   string
	PassphraseEnv string
	KnownHosts    string

	// path + sftp: the remote/local template this destination writes to
	Path string

	// path only: refuse writes when the template's static root is not a
	// real mountpoint (issue #32). Default true; bind mounts opt out.
	RequireMount bool
}

// Spool is the on-disk copy location for unconfirmed jobs.
type Spool struct {
	Dir                string
	RetainAfterSuccess time.Duration
}

// UI holds panel defaults.
type UI struct {
	DefaultProfile     string
	DefaultDestination string
	ReturnHomeAfter    time.Duration
}

// State holds the SQLite location.
type State struct {
	DB string
}

// Network is the panel's Wi-Fi control section (issue #69). Both knobs
// default false, so an existing config keeps its exact behavior: without
// this section the panel never shells out to nmcli.
type Network struct {
	// Control is the master switch for the panel's Network tab. The
	// controller refuses every network action while it is off, and cmd
	// does not wire the network dependencies at all.
	Control bool
	// Sudo runs nmcli through `sudo -n` — the appliance path, enforced
	// by the narrow /etc/sudoers.d/docscan rule (issue #69 contracts).
	// Development boxes that may talk to NetworkManager directly leave
	// it false.
	Sudo bool
}

// Config is the root configuration, fully validated and defaults applied.
type Config struct {
	Display      Display
	Scanner      Scanner
	Pipeline     Pipeline
	Profiles     []Profile
	Destinations []Destination
	Spool        Spool
	UI           UI
	State        State
	Network      Network
}

// rawDisplay mirrors Display with every field optional so "omitted" is
// distinguishable from "explicitly set".
type rawDisplay struct {
	Width  *int `yaml:"width"`
	Height *int `yaml:"height"`
}

// rawScanner mirrors Scanner; Timeout is a string so a bad duration can be
// reported against its field, not against the whole loader.
type rawScanner struct {
	Device           *string  `yaml:"device"`
	Timeout          *string  `yaml:"timeout"`
	ADFReversesStack *bool    `yaml:"adf_reverses_stack"`
	Services         []string `yaml:"services"`
}

type rawPipeline struct {
	Deskew           *bool    `yaml:"deskew"`
	Sharpen          *bool    `yaml:"sharpen"`
	OCR              *string  `yaml:"ocr"`
	OCRLanguage      *string  `yaml:"ocr_language"`
	SkipBlankPages   *bool    `yaml:"skip_blank_pages"`
	DeskewAngleRange *float64 `yaml:"deskew_angle_range"`
	SharpenStrength  *string  `yaml:"sharpen_strength"`
}

type rawProfile struct {
	ID             *string  `yaml:"id"`
	Name           *string  `yaml:"name"`
	PageSize       *string  `yaml:"page_size"`
	Mode           *string  `yaml:"mode"`
	Resolution     *int     `yaml:"resolution"`
	Deskew         *bool    `yaml:"deskew"`
	Sharpen        *bool    `yaml:"sharpen"`
	OCR            *string  `yaml:"ocr"`
	OCRLanguage    *string  `yaml:"ocr_language"`
	SkipBlankPages *bool    `yaml:"skip_blank_pages"`
	Source         *string  `yaml:"source"`
	WidthMm        *float64 `yaml:"width_mm"`
	HeightMm       *float64 `yaml:"height_mm"`
}

// rawDestination mirrors Destination for all three types; validation rejects
// any field that is meaningless for the destination's type.
type rawDestination struct {
	Name                *string `yaml:"name"`
	Type                *string `yaml:"type"`
	BaseURL             *string `yaml:"base_url"`
	Tags                []int   `yaml:"tags"`
	Correspondent       *int    `yaml:"correspondent"`
	DocumentType        *int    `yaml:"document_type"`
	StoragePath         *int    `yaml:"storage_path"`
	Title               *string `yaml:"title"`
	TLSInsecure         *bool   `yaml:"tls_insecure"`
	CustomFields        *string `yaml:"custom_fields"`
	ArchiveSerialNumber *uint32 `yaml:"archive_serial_number"`
	Host                *string `yaml:"host"`
	Port                *int    `yaml:"port"`
	User                *string `yaml:"user"`
	KeyPath             *string `yaml:"key_path"`
	PasswordEnv         *string `yaml:"password_env"`
	PassphraseEnv       *string `yaml:"passphrase_env"`
	Path                *string `yaml:"path"`
	KnownHosts          *string `yaml:"known_hosts"`
	RequireMount        *bool   `yaml:"require_mount"`
}

type rawSpool struct {
	Dir                *string `yaml:"dir"`
	RetainAfterSuccess *string `yaml:"retain_after_success"`
}

type rawUI struct {
	DefaultProfile     *string `yaml:"default_profile"`
	DefaultDestination *string `yaml:"default_destination"`
	ReturnHomeAfter    *string `yaml:"return_home_after"`
}

type rawState struct {
	DB *string `yaml:"db"`
}

// rawNetwork mirrors Network with both fields optional so "omitted" is
// distinguishable from "explicitly set to false". The type is the
// validation: the decoder refuses anything that is not a bool, and
// KnownFields refuses every key this mirror does not carry.
type rawNetwork struct {
	Control *bool `yaml:"control"`
	Sudo    *bool `yaml:"sudo"`
}

type rawConfig struct {
	Display      *rawDisplay      `yaml:"display"`
	Scanner      *rawScanner      `yaml:"scanner"`
	Pipeline     *rawPipeline     `yaml:"pipeline"`
	Profiles     []rawProfile     `yaml:"profiles"`
	Destinations []rawDestination `yaml:"destinations"`
	Spool        *rawSpool        `yaml:"spool"`
	UI           *rawUI           `yaml:"ui"`
	State        *rawState        `yaml:"state"`
	Network      *rawNetwork      `yaml:"network"`
}

// ResolvePath returns the config path: the --config flag value wins, then
// DOCSCAN_CONFIG, then the default (spec § Configuration).
func ResolvePath(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if v := os.Getenv("DOCSCAN_CONFIG"); v != "" {
		return v
	}
	return DefaultPath
}

// Load reads, validates, and returns the configuration from path. Every
// problem found — file read, YAML syntax, unknown keys, and field values —
// is aggregated into one *ConfigError so the panel can show them all.
func Load(path string) (*Config, error) {
	if path == "" {
		path = DefaultPath
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, &ConfigError{Path: path, Message: fmt.Sprintf("read config: %v", err)}
	}
	var raw rawConfig
	if err := strictDecode(data, &raw); err != nil {
		return nil, &ConfigError{Path: path, Message: err.Error()}
	}
	cfg, errs := buildConfig(raw)
	if len(errs) > 0 {
		return nil, &ConfigError{Path: path, Fields: errs}
	}
	return cfg, nil
}

func strictDecode(data []byte, raw *rawConfig) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil // empty file → defaults; validation reports missing profiles/destinations
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true) // unknown keys are a config error naming the key
	if err := dec.Decode(raw); err != nil {
		return fmt.Errorf("invalid config: %v", err)
	}
	var rest any
	err := dec.Decode(&rest)
	if err != nil && err != io.EOF {
		return fmt.Errorf("invalid config: %v", err)
	}
	if err == nil {
		return fmt.Errorf("invalid config: unexpected trailing content")
	}
	return nil
}
