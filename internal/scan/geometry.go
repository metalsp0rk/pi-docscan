package scan

import (
	"fmt"
	"strconv"
	"strings"
)

// Named page sizes in millimeters (spec § Scanner → Page size). Receipt is
// 80 mm wide with the length left to the feeder or the bed.
var namedSizes = map[string][2]float64{
	"letter": {215.9, 279.4},
	"legal":  {215.9, 355.6},
	"a4":     {210, 297},
	"a5":     {148, 210},
	"photo":  {152.4, 101.6}, // 6×4 in
	"card":   {85.6, 54.0},   // business card / CR80 ID-1
}

const (
	receiptWidthMm = 80.0
)

// bedMM reports the reported bed dimensions in millimeters.
func bedMM(caps *Capabilities) (float64, float64, error) {
	if caps == nil {
		return 0, 0, fmt.Errorf("%w: no capabilities", ErrClosedForSize)
	}
	w, h := caps.BedWidth, caps.BedHeight
	unit := strings.ToLower(strings.TrimSpace(caps.BedUnit))
	if w <= 0 || h <= 0 {
		unit = strings.ToLower(strings.TrimSpace(caps.Unit))
		if w <= 0 || h <= 0 {
			return 0, 0, fmt.Errorf("%w: no bed reported", ErrClosedForSize)
		}
	}
	switch unit {
	case "mm":
		return w, h, nil
	case "cm":
		return w * 10, h * 10, nil
	case "in", "inch", "inches":
		return w * 25.4, h * 25.4, nil
	default:
		return 0, 0, fmt.Errorf("%w: unknown bed unit %q", ErrClosedForSize, unit)
	}
}

// ResolveGeometry converts the profile size name to millimeters and rejects
// anything larger than the bed. The error message is the profile-row
// explanation: it names the requested size and the reported bed.
func (c *Capture) ResolveGeometry(req ScanRequest, caps *Capabilities) (Geometry, error) {
	size := strings.ToLower(strings.TrimSpace(req.PageSize))
	w, h, err := sizeMM(size, req)
	if err != nil {
		return Geometry{}, err
	}
	bedW, bedH, err := bedMM(caps)
	if err != nil {
		return Geometry{}, err
	}
	if size == "auto" {
		// Full bed; backend detect option (if any) is expressed via
		// BuildArgs, so the spec table is not used directly.
		return Geometry{WidthMm: bedW, HeightMm: bedH}, nil
	}
	if size == "receipt" {
		w, h = receiptWidthMm, bedH
	}
	if w > bedW || h > bedH {
		return Geometry{}, fmt.Errorf("%w: %s (%s) is larger than the %s bed",
			ErrClosedForSize, sizeName(size), fmtMM(w, h), fmtMM(bedW, bedH))
	}
	return Geometry{WidthMm: w, HeightMm: h}, nil
}

// sizeMM returns the millimeter footprint for a profile size name.
func sizeMM(size string, req ScanRequest) (float64, float64, error) {
	switch size {
	case "", "auto":
		return 0, 0, nil // full bed, resolved against the bed
	case "receipt":
		return receiptWidthMm, 0, nil // height left to the feeder or the bed
	case "photo":
		if (req.WidthMm == 0) != (req.HeightMm == 0) {
			return 0, 0, fmt.Errorf("%w: photo override needs both width_mm and height_mm", ErrClosedForSize)
		}
		if req.WidthMm > 0 {
			return req.WidthMm, req.HeightMm, nil
		}
		w, h := namedSizes["photo"][0], namedSizes["photo"][1]
		return w, h, nil
	default:
		if d, ok := namedSizes[size]; ok {
			return d[0], d[1], nil
		}
		return 0, 0, fmt.Errorf("scan: unknown page size %q", req.PageSize)
	}
}

// sizeName renders a named size in the error message.
func sizeName(size string) string {
	switch size {
	case "auto":
		return "Auto"
	case "receipt":
		return "Receipt"
	case "card":
		return "Business card"
	default:
		// "letter" -> "Letter"
		if size == "" {
			return "Auto"
		}
		return strings.ToUpper(size[:1]) + size[1:]
	}
}

func fmtMM(w, h float64) string {
	return fmt.Sprintf("%s × %s mm", strconv.FormatFloat(w, 'f', -1, 64), strconv.FormatFloat(h, 'f', -1, 64))
}

// ResolveParams picks the closest offered mode and resolution from the
// profile request. The values returned are what scanimage should be told.
// Mode fidelity: lineart < gray < color; nearest by distance, ties favor
// the higher fidelity. Resolution: nearest by absolute distance, ties
// favor the higher value (safer capture).
func (c *Capture) ResolveParams(req ScanRequest, caps *Capabilities) (string, int) {
	mode := pickClosestMode(req.Mode, caps.Modes)
	res := pickClosestResolution(req.Resolution, caps.Resolutions)
	return mode, res
}

// pickClosestMode chooses the offered mode closest to req.Mode.
func pickClosestMode(req string, offered []string) string {
	want := strings.ToLower(strings.TrimSpace(req))
	if want == "" {
		want = "gray"
	}
	if len(offered) == 0 {
		// No offered modes: fall back to the request, which is best effort.
		return want
	}
	// Exact (case-insensitive) match wins.
	for _, m := range offered {
		if strings.ToLower(strings.TrimSpace(m)) == want {
			return m
		}
	}
	fidelity := map[string]int{"lineart": 1, "gray": 2, "color": 3}
	wantFidelity := fidelity[want]
	if wantFidelity == 0 {
		// Unknown mode: fall back to the first offered, fidelity 2.
		wantFidelity = 2
	}
	best, bestDist := offered[0], -1
	for _, m := range offered {
		f := fidelity[strings.ToLower(strings.TrimSpace(m))]
		if f == 0 {
			f = 2
		}
		dist := wantFidelity - f
		if dist < 0 {
			dist = -dist
		}
		// On ties, prefer the higher fidelity.
		if bestDist < 0 || dist < bestDist || (dist == bestDist && f > fidelity[strings.ToLower(strings.TrimSpace(best))]) {
			best, bestDist = m, dist
		}
	}
	return best
}

// pickClosestResolution chooses the offered resolution closest to req.
func pickClosestResolution(want int, offered []int) int {
	if len(offered) == 0 {
		if want <= 0 {
			return 300
		}
		return want
	}
	best, bestDist := offered[0], -1
	for _, r := range offered {
		d := r - want
		if d < 0 {
			d = -d
		}
		if bestDist < 0 || d < bestDist || (d == bestDist && r > best) {
			best, bestDist = r, d
		}
	}
	return best
}
