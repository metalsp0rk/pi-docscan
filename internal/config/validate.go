package config

import (
	"fmt"
	"strings"
	"time"
)

func fieldErr(field, message string) FieldError {
	return FieldError{Field: field, Message: message}
}

func parseDuration(field, value string, errs *[]FieldError) (time.Duration, bool) {
	d, err := time.ParseDuration(value)
	if err != nil {
		*errs = append(*errs, fieldErr(field, fmt.Sprintf("must be a Go duration like 120s, 24h (e.g. %q): %v", "120s", err)))
		return 0, false
	}
	return d, true
}

func buildDisplay(raw *rawDisplay) (Display, []FieldError) {
	d := Display{Width: DefaultDisplayWidth, Height: DefaultDisplayHeight}
	var errs []FieldError
	if raw != nil {
		if raw.Width != nil {
			d.Width = *raw.Width
		}
		if raw.Height != nil {
			d.Height = *raw.Height
		}
	}
	if d.Width < 1 {
		errs = append(errs, fieldErr("display.width", "must be at least 1"))
	}
	if d.Height < 1 {
		errs = append(errs, fieldErr("display.height", "must be at least 1"))
	}
	return d, errs
}

func buildScanner(raw *rawScanner) (Scanner, []FieldError) {
	s := Scanner{Device: "auto", Timeout: DefaultScanTimeout}
	var errs []FieldError
	if raw != nil {
		if raw.Device != nil {
			s.Device = *raw.Device
		}
		if raw.ADFReversesStack != nil {
			s.ADFReversesStack = *raw.ADFReversesStack
		}
		for _, name := range raw.Services {
			n := strings.TrimSpace(name)
			if n == "" {
				errs = append(errs, fieldErr("scanner.services", "entries must not be empty"))
				continue
			}
			if !isUnitName(n) {
				errs = append(errs, fieldErr("scanner.services", fmt.Sprintf("%q is not a valid service name", n)))
			}
			s.Services = append(s.Services, n)
		}
		if raw.Timeout != nil {
			d, ok := parseDuration("scanner.timeout", *raw.Timeout, &errs)
			if ok {
				if d <= 0 {
					errs = append(errs, fieldErr("scanner.timeout", "must be positive"))
				} else {
					s.Timeout = d
				}
			}
		}
	}
	if strings.TrimSpace(s.Device) == "" {
		errs = append(errs, fieldErr("scanner.device", "must not be empty"))
	}
	return s, errs
}

func buildPipeline(raw *rawPipeline) (Pipeline, []FieldError) {
	p := Pipeline{
		Deskew:         false,
		Sharpen:        false,
		OCR:            OCRAuto,
		OCRLanguage:    DefaultOCRLanguage,
		SkipBlankPages: false,
	}
	var errs []FieldError
	if raw != nil {
		if raw.Deskew != nil {
			p.Deskew = *raw.Deskew
		}
		if raw.Sharpen != nil {
			p.Sharpen = *raw.Sharpen
		}
		if raw.SkipBlankPages != nil {
			p.SkipBlankPages = *raw.SkipBlankPages
		}
		if raw.DeskewAngleRange != nil {
			v := *raw.DeskewAngleRange
			allowed := false
			for _, a := range DeskewRanges {
				if a == v {
					allowed = true
				}
			}
			if !allowed {
				errs = append(errs, fieldErr("pipeline.deskew_angle_range", "must be one of 2, 5, 10, 15"))
			} else {
				p.DeskewAngleRange = v
			}
		}
		if raw.SharpenStrength != nil {
			s := strings.ToLower(strings.TrimSpace(*raw.SharpenStrength))
			switch s {
			case "", "default", "gentle", "strong":
				if s == "" {
					s = "default"
				}
				p.SharpenStrength = s
			default:
				errs = append(errs, fieldErr("pipeline.sharpen_strength", "must be one of gentle, default, strong"))
			}
		}
		if raw.OCR != nil {
			mode := OCRMode(strings.TrimSpace(*raw.OCR))
			if mode != OCRAuto && mode != OCROn && mode != OCROff {
				errs = append(errs, fieldErr("pipeline.ocr", fmt.Sprintf("must be one of auto, on, off; got %q", *raw.OCR)))
			} else {
				p.OCR = mode
			}
		}
		if raw.OCRLanguage != nil {
			lang := strings.TrimSpace(*raw.OCRLanguage)
			if lang == "" {
				errs = append(errs, fieldErr("pipeline.ocr_language", "must not be empty"))
			} else if strings.ContainsAny(lang, " \t") {
				errs = append(errs, fieldErr("pipeline.ocr_language", "must not contain spaces or tabs"))
			} else {
				p.OCRLanguage = lang
			}
		}
	}
	return p, errs
}

func pageSizeAllowed(s string) bool {
	switch s {
	case "letter", "legal", "a4", "a5", "receipt", "auto", "photo", "card":
		return true
	}
	return false
}

func modeAllowed(s string) bool {
	switch s {
	case "color", "gray", "lineart":
		return true
	}
	return false
}

func resolutionAllowed(i int) bool {
	switch i {
	case 200, 300, 600:
		return true
	}
	return false
}

func ocrModeValue(s string) (OCRMode, bool) {
	switch OCRMode(strings.TrimSpace(s)) {
	case OCRAuto, OCROn, OCROff:
		return OCRMode(strings.TrimSpace(s)), true
	}
	return "", false
}

func validLang(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, " \t") {
		return false
	}
	return true
}

func trimPtr(s *string) *string {
	if s == nil {
		return nil
	}
	v := strings.TrimSpace(*s)
	return &v
}

// buildProfileIdentity fills name, page size, mode, and resolution — the
// required identity fields — and returns the trimmed values.
func buildProfileIdentity(raw rawProfile, field string) (Profile, []FieldError) {
	var errs []FieldError
	p := Profile{}
	name := trimPtr(raw.Name)
	if name == nil || *name == "" {
		errs = append(errs, fieldErr(field+".name", "is required"))
	} else {
		p.Name = *name
	}
	if raw.ID != nil {
		id := strings.TrimSpace(*raw.ID)
		if id != "" && !isUUID(id) {
			errs = append(errs, fieldErr(field+".id", "must be a UUID when set"))
		} else {
			p.ID = id
		}
	}
	if raw.PageSize == nil || strings.TrimSpace(*raw.PageSize) == "" {
		errs = append(errs, fieldErr(field+".page_size", "is required"))
	} else {
		p.PageSize = strings.TrimSpace(*raw.PageSize)
		if !pageSizeAllowed(p.PageSize) {
			errs = append(errs, fieldErr(field+".page_size", fmt.Sprintf("must be one of letter, legal, a4, a5, receipt, auto, photo, card; got %q", p.PageSize)))
		}
	}
	if raw.Mode == nil || strings.TrimSpace(*raw.Mode) == "" {
		errs = append(errs, fieldErr(field+".mode", "is required"))
	} else {
		p.Mode = strings.TrimSpace(*raw.Mode)
		if !modeAllowed(p.Mode) {
			errs = append(errs, fieldErr(field+".mode", fmt.Sprintf("must be one of color, gray, lineart; got %q", p.Mode)))
		}
	}
	if raw.Resolution == nil {
		errs = append(errs, fieldErr(field+".resolution", "is required"))
	} else {
		p.Resolution = *raw.Resolution
		if !resolutionAllowed(p.Resolution) {
			errs = append(errs, fieldErr(field+".resolution", fmt.Sprintf("must be one of 200, 300, 600; got %d", p.Resolution)))
		}
	}
	return p, errs
}

// buildProfileOverrides fills the per-profile overrides, which inherit the
// pipeline default when nil.
func buildProfileOverrides(raw rawProfile, field, pageSize string, errs []FieldError) (*Profile, []FieldError) {
	p := &Profile{PageSize: pageSize}
	if raw.Deskew != nil {
		p.Deskew = raw.Deskew
	}
	if raw.Sharpen != nil {
		p.Sharpen = raw.Sharpen
	}
	if raw.SkipBlankPages != nil {
		p.SkipBlankPages = raw.SkipBlankPages
	}
	if raw.Source != nil {
		// The pinned source (issue #75) is device vocabulary, so config
		// cannot enumerate it; "auto"/empty means the intent matrix
		// decides, and capture checks a real pin against the live
		// device (an honest error beats scanning the wrong glass).
		src := strings.TrimSpace(*raw.Source)
		if src != "" && !strings.EqualFold(src, "auto") {
			p.Source = &src
		}
	}
	if raw.OCR != nil {
		mode, ok := ocrModeValue(*raw.OCR)
		if !ok {
			errs = append(errs, fieldErr(field+".ocr", fmt.Sprintf("must be one of auto, on, off; got %q", *raw.OCR)))
		} else {
			p.OCR = &mode
		}
	}
	if raw.OCRLanguage != nil {
		lang := strings.TrimSpace(*raw.OCRLanguage)
		if !validLang(lang) {
			errs = append(errs, fieldErr(field+".ocr_language", "must not be empty and must not contain spaces or tabs"))
		} else {
			p.OCRLanguage = &lang
		}
	}
	p.WidthMm, p.HeightMm, errs = photoOverrides(field, raw.WidthMm, raw.HeightMm, pageSize, errs)
	return p, errs
}

func buildProfile(raw rawProfile, idx int) (Profile, []FieldError) {
	field := fmt.Sprintf("profiles[%d]", idx)
	identity, errs := buildProfileIdentity(raw, field)
	p, errs := buildProfileOverrides(raw, field, identity.PageSize, errs)
	p.Name = identity.Name
	p.ID = identity.ID
	p.Mode = identity.Mode
	p.Resolution = identity.Resolution
	return *p, errs
}

func photoOverrides(field string, widthMm, heightMm *float64, pageSize string, errs []FieldError) (*float64, *float64, []FieldError) {
	if widthMm == nil && heightMm == nil {
		return nil, nil, errs
	}
	if pageSize != "photo" {
		errs = append(errs, fieldErr(field+".width_mm", "is only valid for photo page size"))
		return nil, nil, errs
	}
	if widthMm == nil || heightMm == nil {
		errs = append(errs, fieldErr(field+".width_mm", "must be set together with height_mm"))
		return nil, nil, errs
	}
	if *widthMm <= 0 {
		errs = append(errs, fieldErr(field+".width_mm", "must be positive"))
	}
	if *heightMm <= 0 {
		errs = append(errs, fieldErr(field+".height_mm", "must be positive"))
	}
	return widthMm, heightMm, errs
}

// isUnitName guards scanner.services entries: systemd/OpenRC unit names
// are passed to systemctl/rc-service, so keep them to safe characters.
func isUnitName(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-' || r == '_' || r == '.' || r == '@' || r == ':':
		default:
			return false
		}
	}
	return true
}

// isUUID accepts canonical 8-4-4-4-12 hex (case-insensitive).
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				return false
			}
		}
	}
	return true
}
