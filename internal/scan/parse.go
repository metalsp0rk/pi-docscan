package scan

import (
	"regexp"
	"strconv"
	"strings"
)

// Device is one scanner discoverable via scanimage -L.
type Device struct {
	Name string // the name scanimage reports (trimmed, e.g. "EPSON")
}

// Capabilities is the parsed summary of what a device can do. It never
// contains SANE option names in a form a screen could display — names are
// recorded here for logs and for the capture driver's option selection.
type Capabilities struct {
	Device         string
	Sources        []string // discovered source names (first is Default)
	Modes          []string // e.g. Color, Gray, Lineart
	Resolutions    []int    // ints, ascending, deduped
	Unit           string   // geometry unit suffix, e.g. "mm", "in", "cm"; "" when unknown
	Feeder         bool
	FeederSource   string // the matched feeder source name for logging; "" when none
	Duplex         bool
	DuplexSource   string // the matched duplex source/option name for logging; "" when none
	PageSizeOption string // the page-size option name, "" when none
	PageSizeValues []string
	OriginX        float64
	OriginY        float64
	BedWidth       float64
	BedHeight      float64
	BedUnit        string
}

// ParseDevices reads `scanimage -L` output into devices. Backends quote the
// name with backticks (`Canon`) or single/double quotes ('EPSON'); the
// parser accepts all three and tolerates surrounding whitespace. Malformed
// lines are skipped rather than aborting the whole listing.
func ParseDevices(raw string) ([]Device, error) {
	var out []Device
	for _, line := range strings.Split(raw, "\n") {
		name, ok := parseDeviceLine(strings.TrimSpace(line))
		if !ok {
			continue
		}
		if !isDeviceDup(out, name) {
			out = append(out, Device{Name: name})
		}
	}
	return out, nil
}

// parseDeviceLine extracts the quoted device name from a scanimage -L line.
func parseDeviceLine(line string) (string, bool) {
	if !strings.Contains(strings.ToLower(line), "device") {
		return "", false
	}
	// SANE quotes the device name with a backtick and a single quote:
	//   device `EPSON' is a flatbed scanner
	if i := strings.Index(line, "`"); i >= 0 {
		rest := line[i+1:]
		end := strings.IndexAny(rest, `'"`)
		if end > 0 {
			return strings.TrimSpace(rest[:end]), true
		}
	}
	// Some backends use matching quotes instead.
	for _, q := range []string{"'", `"`} {
		if name, ok := quotedTokenAfter(line, q); ok && name != "" {
			return name, true
		}
	}
	return "", false
}

func isDeviceDup(list []Device, name string) bool {
	for _, d := range list {
		if d.Name == name {
			return true
		}
	}
	return false
}

// ParseCapabilities reads `scanimage -A -d <device>` output into a capability
// set. Parsing is deliberately tolerant: unknown lines are skipped, a bad
// token never aborts the whole parse, and every source/option is recorded
// for the log.
func ParseCapabilities(raw string) (*Capabilities, error) {
	c := &Capabilities{}
	options := map[string][]string{} // option name -> quoted values
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// The device line: `Device: 'CANON' is a flatbed scanner`
		if strings.HasPrefix(line, "Device:") {
			if n, ok := extractQuotedAfter(line, "Device:"); ok {
				c.Device = n
			}
			continue
		}
		// Geometry line: `Geometry: low 0.000x0.000mm high 215.900x279.400mm`
		if strings.Contains(strings.ToLower(line), "geometry") {
			c.parseGeometry(line)
			continue
		}
		opt, values := parseOptionLine(line)
		if opt == "" {
			continue
		}
		// Source is the source-name selector; it is not an availability flag.
		if strings.EqualFold(opt, "source") {
			c.Sources = values
			continue
		}
		switch strings.ToLower(opt) {
		case "resolution":
			c.Resolutions = parseInts(values)
		case "mode":
			c.Modes = values
		case "source":
			c.Sources = values
		}
		if containsFold(opt, "page size") {
			c.PageSizeOption = opt
			c.PageSizeValues = values
		}
		options[opt] = values
	}
	c.resolveFeederDuplex(options)
	return c, nil
}

// resolveFeederDuplex derives feeder/duplex from the parsed sources and
// options. Feeder support is judged from the source names (they are
// physical source labels, not availability flags). Duplex support is
// judged from any option whose name looks like duplex and whose values are
// not an explicit "no".
func (c *Capabilities) resolveFeederDuplex(options map[string][]string) {
	// Feeder via sources.
	for _, s := range c.Sources {
		if isFeederToken(s) {
			c.Feeder = true
			if c.FeederSource == "" {
				c.FeederSource = s
			}
			// A feeder source whose name also says "duplex" proves duplex too.
			if !c.Duplex && strings.Contains(strings.ToLower(s), "duplex") {
				c.Duplex = true
				c.DuplexSource = s
			}
		}
	}
	// Feeder via options (ADF / FEEDER option with true value).
	if !c.Feeder {
		for name, values := range options {
			if isFeederToken(name) && !isNegated(values) {
				c.Feeder = true
				c.FeederSource = name
				break
			}
		}
	}
	// Duplex via options, from any name containing the token.
	if !c.Duplex {
		for name, values := range options {
			if strings.Contains(strings.ToLower(name), "duplex") && !isNegated(values) {
				c.Duplex = true
				c.DuplexSource = name
				break
			}
		}
	}
}

// isNegated reports whether every quoted value is an explicit "no".
func isNegated(values []string) bool {
	if len(values) == 0 {
		return false
	}
	for _, v := range values {
		k := strings.ToLower(strings.TrimSpace(v))
		if k != "" && k != "no" && k != "false" && k != "off" && k != "0" {
			return false
		}
	}
	return true
}

// isFeederToken matches feeder-ish source/option names: ADF, ADF Duplex,
// ADF Front, ADF Back, FEEDER, and anything containing "feeder" or "adf".
// Bare Flatbed/Default/Plain never counts.
func isFeederToken(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" || low == "default" || low == "flatbed" || low == "flat" || low == "plain" {
		return false
	}
	return strings.Contains(low, "feeder") || strings.Contains(low, "adf")
}

// parseOptionLine extracts the option name and its quoted values from one
// option block line (e.g. `ADF Duplex: 'no'` or `Resolution: '75' '100'`).
func parseOptionLine(line string) (string, []string) {
	colon := strings.Index(line, ":")
	if colon < 0 {
		return "", nil
	}
	opt := strings.TrimSpace(line[:colon])
	if opt == "" || strings.ContainsAny(opt, "'\"") {
		return "", nil
	}
	// Option names may contain spaces, dashes, and dots (ADF Duplex,
	// Page Size, ADF Front). Anything else is not an option block.
	if !regexp.MustCompile(`^[A-Za-z][A-Za-z0-9 _\-\.]*$`).MatchString(opt) {
		return "", nil
	}
	rest := line[colon+1:]
	quoted := quotedTokens(rest, `'`)
	if len(quoted) == 0 {
		quoted = quotedTokens(rest, `"`)
	}
	return opt, quoted
}

// quotedTokens pulls every quoted token (either quote style).
func quotedTokens(rest string, quote string) []string {
	var out []string
	rest = strings.TrimSpace(rest)
	for len(rest) > 0 {
		start := strings.Index(rest, quote)
		if start < 0 {
			break
		}
		rest = rest[start+1:]
		end := strings.Index(rest, quote)
		if end < 0 {
			break
		}
		trimmed := strings.TrimSpace(rest[:end])
		if trimmed != "" {
			out = append(out, trimmed)
		}
		rest = rest[end+1:]
	}
	return out
}

// quotedTokenAfter pulls the first token after the first quote char in line.
func quotedTokenAfter(line string, quote string) (string, bool) {
	start := strings.Index(line, quote)
	if start < 0 {
		return "", false
	}
	rest := line[start+1:]
	end := strings.Index(rest, quote)
	if end < 0 {
		return "", false
	}
	return strings.TrimSpace(rest[:end]), true
}

// extractQuotedAfter returns the first quoted token after `prefix`.
func extractQuotedAfter(line, prefix string) (string, bool) {
	idx := strings.Index(line, prefix)
	if idx < 0 {
		return "", false
	}
	rest := line[idx+len(prefix):]
	toks := quotedTokens(rest, `'`)
	if len(toks) == 0 {
		toks = quotedTokens(rest, `"`)
	}
	if len(toks) == 0 {
		return "", false
	}
	return toks[0], true
}

func parseInts(values []string) []int {
	var out []int
	for _, v := range values {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err == nil && n > 0 && !containsInt(out, n) {
			out = append(out, n)
		}
	}
	// Sort ascending (simple insertion sort; the list is short).
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func containsInt(list []int, n int) bool {
	for _, v := range list {
		if v == n {
			return true
		}
	}
	return false
}

func (c *Capabilities) parseGeometry(line string) {
	lower := strings.ToLower(line)
	if i := strings.Index(lower, "high"); i >= 0 {
		rest := strings.TrimSpace(line[i+len("high"):])
		// Strip the "low ..." tail before parsing the pair (issue #46):
		// a backend that prints the whole pair on one line puts the
		// high pair first, and losing it degrades the bed-size check
		// to unknown.
		if j := strings.Index(strings.ToLower(rest), "low"); j >= 0 {
			rest = strings.TrimSpace(rest[:j])
		}
		if w, h, unit, ok := parseGeometryPair(rest); ok {
			c.BedWidth, c.BedHeight, c.BedUnit = w, h, unit
			if c.Unit == "" {
				c.Unit = unit
			}
		}
	}
	if i := strings.Index(lower, "low"); i >= 0 {
		rest := strings.TrimSpace(line[i+len("low"):])
		// Strip the "high ..." tail before parsing the pair.
		if j := strings.Index(strings.ToLower(rest), "high"); j >= 0 {
			rest = strings.TrimSpace(rest[:j])
		}
		if x, y, unit, ok := parseGeometryPair(rest); ok {
			c.OriginX, c.OriginY = x, y
			if c.Unit == "" {
				c.Unit = unit
			}
		}
	}
}

// parseGeometryPair parses "215.900x279.400mm" into width, height, unit.
func parseGeometryPair(s string) (float64, float64, string, bool) {
	s = strings.TrimSpace(s)
	m := regexp.MustCompile(`^([0-9.]+)x([0-9.]+)([a-zA-Z]+)$`).FindStringSubmatch(s)
	if m == nil {
		return 0, 0, "", false
	}
	w, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, 0, "", false
	}
	h, err := strconv.ParseFloat(m[2], 64)
	if err != nil {
		return 0, 0, "", false
	}
	return w, h, m[3], true
}

func containsFold(s, substr string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(substr))
}
