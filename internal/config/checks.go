package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"os/exec"
)

// Fixed panel sentences from docs/specification.md § Errors the person sees.
// They are stable so the panel copy (issue #14) can rely on them.
const (
	// SentenceScanNotInstalled is shown when scanimage is not on PATH.
	SentenceScanNotInstalled = "Scanning is not installed."
	// SentenceNoScanner is shown when no scanner device is present.
	SentenceNoScanner = "No scanner found. Check the cable."
	// SentenceOCRUnavailable is shown when tesseract is not on PATH.
	SentenceOCRUnavailable = "Text recognition is not installed."
	// SentenceJobsQueued is shown when a destination host cannot be reached.
	SentenceJobsQueued = "Saved on this device. It will send when it can."
	// SentenceNetworkTabUnavailable is what a missing network tool costs:
	// the panel's Network tab reports itself unavailable instead of
	// pretending (issue #69). Fatal=never — the scanner still scans.
	SentenceNetworkTabUnavailable = "The Network tab will report unavailable."
)

// Severity of one Check.
type Severity int

const (
	// SeverityOK means the check passed.
	SeverityOK Severity = iota
	// SeverityFatal means the process must not start.
	SeverityFatal
	// SeverityDegraded means the process starts but with a reduced capability.
	SeverityDegraded
	// SeverityWarning means the process starts but logs a warning.
	SeverityWarning
)

func (s Severity) String() string {
	switch s {
	case SeverityOK:
		return "ok"
	case SeverityFatal:
		return "fatal"
	case SeverityDegraded:
		return "degraded"
	case SeverityWarning:
		return "warning"
	}
	return "unknown"
}

// Check is the outcome of one startup check. Message is empty when the
// check passes. Name is a stable identifier ("state_dir", "scanimage",
// "destination:<name>", ...) so callers can group or log them.
type Check struct {
	Name     string
	Severity Severity
	Message  string
}

// FatalChecks filters a Check list down to checks that must prevent startup.
func FatalChecks(checks []Check) []Check {
	var out []Check
	for _, c := range checks {
		if c.Severity == SeverityFatal {
			out = append(out, c)
		}
	}
	return out
}

// DegradedChecks filters a Check list down to checks that degrade the start.
func DegradedChecks(checks []Check) []Check {
	var out []Check
	for _, c := range checks {
		if c.Severity == SeverityDegraded {
			out = append(out, c)
		}
	}
	return out
}

// WarningChecks filters a Check list down to warnings to log at warn level.
func WarningChecks(checks []Check) []Check {
	var out []Check
	for _, c := range checks {
		if c.Severity == SeverityWarning {
			out = append(out, c)
		}
	}
	return out
}

// DefaultProbeTimeout bounds a destination host probe. A few seconds is
// enough to tell "unreachable" from "slow", and unreachable is retryable.
const DefaultProbeTimeout = 3 * time.Second

// Checks carries injectable probes. Nil probe functions skip the matching
// checks, so tests drive behavior with fakes and production wires real
// probes (cmd/docscan, not this package).
type Checks struct {
	// LookPath finds an executable on PATH (os.LookPath in production).
	LookPath func(name string) (string, error)
	// ProbeTCP connects to host:port and returns nil on success.
	ProbeTCP func(host string, port int, timeout time.Duration) error
	// HasDevice reports whether a scanner device is present.
	HasDevice func() (bool, error)
	// HasNetworkTool reports whether the binaries the Network tab needs
	// are installed (issue #69). nmcli is always required; sudo only
	// when network.sudo is set. why names the missing tool so the
	// degraded line tells the operator what to install. Nil means the
	// probe is not wired (cmd/docscan wires it, like HasDevice) and the
	// check is skipped.
	HasNetworkTool func(sudo bool) (nmcli bool, sudoOK bool, why string)
}

// DefaultChecks returns Checks wired to the operating system: real PATH
// lookup and real TCP probes. Device detection is intentionally left nil —
// it belongs to the scan package (issue #4), which cmd wires in.
func DefaultChecks() Checks {
	return Checks{
		LookPath: defaultLookPath,
		ProbeTCP: DefaultProbeTCP,
	}
}

// DefaultProbeTCP is the production TCP probe: dial host:port with a short
// timeout. It reports whatever the dialer returned, and never logs or reads
// credentials.
func DefaultProbeTCP(host string, port int, timeout time.Duration) error {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), timeout)
	if err != nil {
		return err
	}
	return conn.Close()
}

// defaultLookPath is the production PATH lookup. It returns the error from
// exec.LookPath as-is; callers treat any error as "not installed".
func defaultLookPath(name string) (string, error) {
	return exec.LookPath(name)
}

// destPort returns the port to probe for a destination: the sftp port, or
// the paperless base_url port, defaulting to 443 (https) or 80 (http).
func destPort(d Destination) int {
	if d.Type == DestinationSFTP {
		if d.Port > 0 {
			return d.Port
		}
		return 22
	}
	if d.Type == DestinationPaperless {
		u, err := url.Parse(d.BaseURL)
		if err != nil || u.Host == "" {
			return 443
		}
		if _, port, err := net.SplitHostPort(u.Host); err == nil {
			if p, err := strconv.Atoi(port); err == nil && p > 0 {
				return p
			}
		}
		if u.Scheme == "http" {
			return 80
		}
		return 443
	}
	return 0
}

func destHostname(d Destination) string {
	if d.Type == DestinationSFTP {
		return d.Host
	}
	if d.Type == DestinationPaperless {
		u, err := url.Parse(d.BaseURL)
		if err != nil {
			return ""
		}
		if h, _, err := net.SplitHostPort(u.Host); err == nil {
			return h
		}
		return u.Host
	}
	return ""
}

func writableDir(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("directory %q is not accessible: %v", dir, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("directory %q is not a directory", dir)
	}
	tmp, err := os.CreateTemp(dir, ".docscan-check-*")
	if err != nil {
		return fmt.Errorf("directory %q is not writable: %v", dir, err)
	}
	tmp.Close()
	if err := os.Remove(tmp.Name()); err != nil {
		return fmt.Errorf("could not clean up temp file in %q: %v", dir, err)
	}
	return nil
}

// CheckStateDir verifies the state directory (the parent of state.db) is writable.
func (c *Checks) CheckStateDir(dbPath string) Check {
	dir := filepath.Dir(dbPath)
	if err := writableDir(dir); err != nil {
		return Check{Name: "state_dir", Severity: SeverityFatal, Message: err.Error()}
	}
	return Check{Name: "state_dir", Severity: SeverityOK}
}

// CheckSpoolDir verifies the spool directory is writable.
func (c *Checks) CheckSpoolDir(dir string) Check {
	if err := writableDir(dir); err != nil {
		return Check{Name: "spool_dir", Severity: SeverityFatal, Message: err.Error()}
	}
	return Check{Name: "spool_dir", Severity: SeverityOK}
}

// CheckScanimage reports whether scanimage is on PATH.
func (c *Checks) CheckScanimage() Check {
	if c.LookPath == nil {
		return Check{Name: "scanimage", Severity: SeverityOK}
	}
	if _, err := c.LookPath("scanimage"); err != nil {
		return Check{Name: "scanimage", Severity: SeverityDegraded, Message: SentenceScanNotInstalled}
	}
	return Check{Name: "scanimage", Severity: SeverityOK}
}

// CheckDevice reports whether a scanner device is present.
func (c *Checks) CheckDevice() Check {
	if c.HasDevice == nil {
		return Check{Name: "scanner_device", Severity: SeverityOK}
	}
	ok, err := c.HasDevice()
	if err != nil {
		return Check{Name: "scanner_device", Severity: SeverityDegraded, Message: SentenceNoScanner}
	}
	if !ok {
		return Check{Name: "scanner_device", Severity: SeverityDegraded, Message: SentenceNoScanner}
	}
	return Check{Name: "scanner_device", Severity: SeverityOK}
}

// CheckTesseract reports whether tesseract is on PATH.
func (c *Checks) CheckTesseract() Check {
	if c.LookPath == nil {
		return Check{Name: "tesseract", Severity: SeverityOK}
	}
	if _, err := c.LookPath("tesseract"); err != nil {
		return Check{Name: "tesseract", Severity: SeverityDegraded, Message: SentenceOCRUnavailable}
	}
	return Check{Name: "tesseract", Severity: SeverityOK}
}

// CheckDestination probes the host of one network destination. Path
// destinations have no host and are skipped.
func (c *Checks) CheckDestination(d Destination) Check {
	if d.Type != DestinationPaperless && d.Type != DestinationSFTP {
		return Check{Name: "destination:" + d.Name, Severity: SeverityOK}
	}
	if c.ProbeTCP == nil {
		return Check{Name: "destination:" + d.Name, Severity: SeverityOK}
	}
	host := destHostname(d)
	port := destPort(d)
	if host == "" || port == 0 {
		return Check{Name: "destination:" + d.Name, Severity: SeverityOK}
	}
	if err := c.ProbeTCP(host, port, DefaultProbeTimeout); err != nil {
		return Check{Name: "destination:" + d.Name, Severity: SeverityDegraded, Message: SentenceJobsQueued}
	}
	return Check{Name: "destination:" + d.Name, Severity: SeverityOK}
}

// CheckNetworkTool reports whether the panel can reach NetworkManager at
// all (issue #69). It is silent unless network.control is on — a disabled
// Network tab has nothing to probe — and never fatal: a missing nmcli or
// sudo costs the tab, not the scanner. The degraded line names the missing
// tool and says what it costs, so the operator has the whole sentence.
func (c *Checks) CheckNetworkTool(control, sudo bool) Check {
	const name = "network_tools"
	if !control || c.HasNetworkTool == nil {
		return Check{Name: name, Severity: SeverityOK}
	}
	nmcli, sudoOK, why := c.HasNetworkTool(sudo)
	if nmcli && sudoOK {
		return Check{Name: name, Severity: SeverityOK}
	}
	if strings.TrimSpace(why) == "" {
		why = "nmcli" // the probe refused without a name: say the usual one
	}
	return Check{
		Name:     name,
		Severity: SeverityDegraded,
		Message:  fmt.Sprintf("%s is not installed. %s", why, SentenceNetworkTabUnavailable),
	}
}

// CheckPaperlessTLS returns a warning check for any paperless destination
// configured with tls_insecure.
func (c *Checks) CheckPaperlessTLS(destinations []Destination) []Check {
	var out []Check
	for _, d := range destinations {
		if d.Type != DestinationPaperless || !d.TLSInsecure {
			continue
		}
		out = append(out, Check{
			Name:     "paperless_tls:" + d.Name,
			Severity: SeverityWarning,
			Message:  fmt.Sprintf("tls_insecure is set for destination %q; TLS certificates will not be verified", d.Name),
		})
	}
	return out
}

// Run executes every startup check against cfg and returns the full list
// (passing checks included). Use the FatalChecks/DegradedChecks/WarningChecks
// filters to act on the result.
func (c *Checks) Run(cfg *Config) []Check {
	var checks []Check
	checks = append(checks, c.CheckStateDir(cfg.State.DB))
	checks = append(checks, c.CheckSpoolDir(cfg.Spool.Dir))
	checks = append(checks, c.CheckScanimage())
	checks = append(checks, c.CheckDevice())
	checks = append(checks, c.CheckTesseract())
	checks = append(checks, c.CheckNetworkTool(cfg.Network.Control, cfg.Network.Sudo))
	for _, d := range cfg.Destinations {
		checks = append(checks, c.CheckDestination(d))
	}
	checks = append(checks, c.CheckPaperlessTLS(cfg.Destinations)...)
	return checks
}

// HasWarnings reports whether any check is a warning.
func HasWarnings(checks []Check) bool {
	return len(WarningChecks(checks)) > 0
}
