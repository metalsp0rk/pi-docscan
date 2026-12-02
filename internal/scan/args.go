package scan

import (
	"fmt"
	"strconv"
	"strings"
)

// flatbedSource returns the flatbed source name: the first non-feeder,
// non-duplex source. "" means the backend default (Default).
func flatbedSource(caps *Capabilities) string {
	for _, s := range caps.Sources {
		low := strings.ToLower(strings.TrimSpace(s))
		if low == "" || low == "default" {
			continue // Default source only counts when no flatbed is known
		}
		if !strings.Contains(low, "feeder") && !strings.Contains(low, "adf") && !strings.Contains(low, "duplex") {
			return s
		}
	}
	if len(caps.Sources) > 0 {
		return caps.Sources[0]
	}
	return ""
}

// sourceFor selects the scan image source for a request. A profile-pinned
// source (issue #75) wins when the device actually offers it — matched
// case-insensitively, replayed in the device's own spelling — and is an
// honest error when it does not: a pin that quietly fell back to the
// flatbed would scan the wrong glass. Otherwise the panel-intent matrix
// decides, and hardware duplex is used only for both-sides requests.
func sourceFor(req ScanRequest, caps *Capabilities) (string, error) {
	if pin := strings.ToLower(strings.TrimSpace(req.Source)); pin != "" {
		for _, s := range caps.Sources {
			if strings.ToLower(strings.TrimSpace(s)) == pin {
				return s, nil
			}
		}
		return "", fmt.Errorf("scan: scanner %s has no source %q", caps.Device, req.Source)
	}
	if req.Side == BothSides && caps.Duplex && caps.DuplexSource != "" {
		return caps.DuplexSource, nil
	}
	if req.Side == BothSides && caps.Feeder && caps.FeederSource != "" {
		return caps.FeederSource, nil
	}
	if req.Side == OneSide && req.Pages == WholeStack && caps.Feeder && caps.FeederSource != "" {
		return caps.FeederSource, nil
	}
	// Prefer flatbed (unless Whole stack with a feeder). Feeder-only device
	// falls through to the feeder; nothing else means the backend default.
	if name := flatbedSource(caps); name != "" {
		return name, nil
	}
	return caps.FeederSource, nil
}

// pageSizeOptionNames are the profile names the backend may accept via a
// discovered page-size option (spec § Scanner → Page size).
var pageSizeOptionNames = map[string]bool{
	"letter": true, "legal": true, "a4": true, "a5": true,
	"auto": true, "photo": true, "card": true,
}

// BuildArgs constructs the scanimage command line (sans `scanimage` itself).
// Mode/resolution come from the closest-offered selection; the format is
// PNG; the source is chosen per the panel-intent matrix; page size is the
// discovered page-size option where the backend offers it, otherwise
// geometry flags in the unit scanimage -A reported.
func (c *Capture) BuildArgs(req ScanRequest, caps *Capabilities, geom Geometry) ([]string, error) {
	if caps == nil {
		return nil, fmt.Errorf("%w: no capabilities", ErrClosedForSize)
	}
	mode, res := c.ResolveParams(req, caps)
	args := []string{
		"--mode=" + mode,
		"--resolution=" + strconv.Itoa(res),
		"--format=png",
	}
	src, err := sourceFor(req, caps)
	if err != nil {
		return nil, err
	}
	if src != "" {
		args = append(args, "--source="+src)
	}
	name := strings.ToLower(strings.TrimSpace(req.PageSize))
	if name == "" {
		name = "auto"
	}
	// Photo with a custom width/height cannot ride the page-size option.
	hasCustomPhoto := name == "photo" && req.WidthMm > 0 && req.HeightMm > 0
	if !hasCustomPhoto && pageSizeOptionNames[name] && optionHas(caps, name) {
		args = append(args, "--page-size="+name)
		return args, nil
	}
	return append(args, geometryArgs(geom, caps)...), nil
}

// optionHas reports whether the discovered page-size option offers `name`.
func optionHas(caps *Capabilities, name string) bool {
	for _, v := range caps.PageSizeValues {
		if strings.ToLower(strings.TrimSpace(v)) == name {
			return true
		}
	}
	return false
}

// geometryArgs maps resolved millimeters to the reported unit. Origin is
// already in the reported unit (recorded in parseGeometry) and passes
// through unchanged.
func geometryArgs(geom Geometry, caps *Capabilities) []string {
	unit := reportedUnit(caps)
	if unit == "" {
		unit = "mm"
	}
	w, h := scaleMM(geom.WidthMm, unit), scaleMM(geom.HeightMm, unit)
	return []string{
		"-l", trimFloat(caps.OriginX),
		"-t", trimFloat(caps.OriginY),
		"-x", trimFloat(w),
		"-y", trimFloat(h),
	}
}

// reportedUnit returns the reported geometry unit, defaulting to "mm".
func reportedUnit(caps *Capabilities) string {
	u := strings.ToLower(strings.TrimSpace(caps.Unit))
	if u == "" {
		u = strings.ToLower(strings.TrimSpace(caps.BedUnit))
	}
	return u
}

// scaleMM converts millimeters to the reported unit.
func scaleMM(mm float64, unit string) float64 {
	switch unit {
	case "mm":
		return mm
	case "cm":
		return mm / 10
	case "in", "inch", "inches":
		return mm / 25.4
	default:
		// Unknown unit: hand the backend millimeters (its -A line may be
		// trustworthy enough to try).
		return mm
	}
}

func trimFloat(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}
