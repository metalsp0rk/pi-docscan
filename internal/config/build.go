package config

import (
	"fmt"
	"strings"
)

// ResolvedProfile is the effective per-profile view: page size/mode/
// resolution come from the profile; pipeline defaults are filled in where
// the profile does not override.
type ResolvedProfile struct {
	Name           string
	PageSize       string
	Mode           string
	Resolution     int
	Deskew         bool
	Sharpen        bool
	OCR            OCRMode
	OCRLanguage    string
	SkipBlankPages bool
	WidthMm        *float64
	HeightMm       *float64
}

// ResolveProfile merges a profile over pipeline defaults. It is pure and
// tested standalone; it does no I/O.
func ResolveProfile(profile Profile, pipeline Pipeline) ResolvedProfile {
	rp := ResolvedProfile{
		Name:           profile.Name,
		PageSize:       profile.PageSize,
		Mode:           profile.Mode,
		Resolution:     profile.Resolution,
		Deskew:         pipeline.Deskew,
		Sharpen:        pipeline.Sharpen,
		OCR:            pipeline.OCR,
		OCRLanguage:    pipeline.OCRLanguage,
		SkipBlankPages: pipeline.SkipBlankPages,
		WidthMm:        profile.WidthMm,
		HeightMm:       profile.HeightMm,
	}
	if profile.Deskew != nil {
		rp.Deskew = *profile.Deskew
	}
	if profile.Sharpen != nil {
		rp.Sharpen = *profile.Sharpen
	}
	if profile.OCR != nil {
		rp.OCR = *profile.OCR
	}
	if profile.OCRLanguage != nil {
		rp.OCRLanguage = *profile.OCRLanguage
	}
	if profile.SkipBlankPages != nil {
		rp.SkipBlankPages = *profile.SkipBlankPages
	}
	return rp
}

// EffectiveProfile returns the resolved profile for name, or false if the
// name does not exist.
func (c *Config) EffectiveProfile(name string) (ResolvedProfile, bool) {
	for _, p := range c.Profiles {
		if p.Name == name {
			return ResolveProfile(p, c.Pipeline), true
		}
	}
	return ResolvedProfile{}, false
}

// EffectiveDestination returns the destination for name, or false if absent.
func (c *Config) EffectiveDestination(name string) (Destination, bool) {
	for _, d := range c.Destinations {
		if d.Name == name {
			return d, true
		}
	}
	return Destination{}, false
}

func buildSpool(raw *rawSpool) (Spool, []FieldError) {
	s := Spool{Dir: DefaultSpoolDir, RetainAfterSuccess: DefaultRetainAfterOK}
	var errs []FieldError
	if raw != nil {
		if raw.Dir != nil {
			s.Dir = strings.TrimSpace(*raw.Dir)
		}
		if raw.RetainAfterSuccess != nil {
			d, ok := parseDuration("spool.retain_after_success", *raw.RetainAfterSuccess, &errs)
			if ok {
				if d < 0 {
					errs = append(errs, fieldErr("spool.retain_after_success", "must not be negative"))
				} else {
					s.RetainAfterSuccess = d
				}
			}
		}
	}
	if s.Dir == "" {
		errs = append(errs, fieldErr("spool.dir", "must not be empty"))
	}
	return s, errs
}

func buildUI(raw *rawUI) (UI, []FieldError) {
	u := UI{ReturnHomeAfter: DefaultReturnHomeAfter}
	var errs []FieldError
	if raw != nil {
		if raw.DefaultProfile != nil {
			u.DefaultProfile = strings.TrimSpace(*raw.DefaultProfile)
		}
		if raw.DefaultDestination != nil {
			u.DefaultDestination = strings.TrimSpace(*raw.DefaultDestination)
		}
		if raw.ReturnHomeAfter != nil {
			d, ok := parseDuration("ui.return_home_after", *raw.ReturnHomeAfter, &errs)
			if ok {
				if d <= 0 {
					errs = append(errs, fieldErr("ui.return_home_after", "must be positive"))
				} else {
					u.ReturnHomeAfter = d
				}
			}
		}
	}
	return u, errs
}

func buildState(raw *rawState) (State, []FieldError) {
	s := State{DB: DefaultStateDB}
	var errs []FieldError
	if raw != nil && raw.DB != nil {
		s.DB = strings.TrimSpace(*raw.DB)
	}
	if s.DB == "" {
		errs = append(errs, fieldErr("state.db", "must not be empty"))
	}
	return s, errs
}

// buildNetwork resolves the optional network section (issue #69). Absent
// or empty means both knobs false: the panel's Network tab stays off and
// nmcli is never run, which is what every existing install expects. The
// section carries no value rules beyond "a bool is a bool", and the strict
// decoder already reports anything else, so this builds and cannot reject.
func buildNetwork(raw *rawNetwork) Network {
	n := Network{}
	if raw == nil {
		return n
	}
	if raw.Control != nil {
		n.Control = *raw.Control
	}
	if raw.Sudo != nil {
		n.Sudo = *raw.Sudo
	}
	return n
}

func checkUIReferences(ui UI, profiles []Profile, destinations []Destination) []FieldError {
	var errs []FieldError
	if ui.DefaultProfile != "" {
		found := false
		for _, p := range profiles {
			if p.Name == ui.DefaultProfile {
				found = true
				break
			}
		}
		if !found {
			errs = append(errs, fieldErr("ui.default_profile", fmt.Sprintf("unknown profile %q", ui.DefaultProfile)))
		}
	}
	if ui.DefaultDestination != "" {
		found := false
		for _, d := range destinations {
			if d.Name == ui.DefaultDestination {
				found = true
				break
			}
		}
		if !found {
			errs = append(errs, fieldErr("ui.default_destination", fmt.Sprintf("unknown destination %q", ui.DefaultDestination)))
		}
	}
	return errs
}

func uniqueNameErrors(names []string, kind string) []FieldError {
	var errs []FieldError
	seen := map[string]bool{}
	for i, name := range names {
		if name == "" {
			continue
		}
		if seen[name] {
			errs = append(errs, fieldErr(fmt.Sprintf("%s[%d].name", kind, i), fmt.Sprintf("duplicate %s name %q", singularKind(kind), name)))
		}
		seen[name] = true
	}
	return errs
}

func singularKind(kind string) string {
	if kind == "profiles" {
		return "profile"
	}
	if kind == "destinations" {
		return "destination"
	}
	return kind
}

func buildProfiles(raw []rawProfile) ([]Profile, []FieldError) {
	var errs []FieldError
	profiles := make([]Profile, 0, len(raw))
	for i, rawProfile := range raw {
		p, errs1 := buildProfile(rawProfile, i)
		errs = append(errs, errs1...)
		profiles = append(profiles, p)
	}
	// Profile NAMES are display-only since issue #58 (profiles are keyed
	// by id), so duplicates are allowed here; destination names stay
	// unique because they select live objects.
	if len(profiles) == 0 {
		errs = append(errs, fieldErr("profiles", "at least one profile is required"))
	}
	return profiles, errs
}

func buildDestinations(raw []rawDestination) ([]Destination, []FieldError) {
	var errs []FieldError
	destinations := make([]Destination, 0, len(raw))
	for i, rawDestination := range raw {
		d, errs1 := buildDestination(rawDestination, i)
		errs = append(errs, errs1...)
		destinations = append(destinations, d)
	}
	names := make([]string, 0, len(destinations))
	for _, d := range destinations {
		names = append(names, d.Name)
	}
	errs = append(errs, uniqueNameErrors(names, "destinations")...)
	if len(destinations) == 0 {
		errs = append(errs, fieldErr("destinations", "at least one destination is required"))
	}
	return destinations, errs
}

func buildConfig(raw rawConfig) (*Config, []FieldError) {
	var errs []FieldError

	display, errs1 := buildDisplay(raw.Display)
	errs = append(errs, errs1...)
	scanner, errs2 := buildScanner(raw.Scanner)
	errs = append(errs, errs2...)
	pipeline, errs3 := buildPipeline(raw.Pipeline)
	errs = append(errs, errs3...)
	profiles, errs4 := buildProfiles(raw.Profiles)
	errs = append(errs, errs4...)
	destinations, errs5 := buildDestinations(raw.Destinations)
	errs = append(errs, errs5...)
	spool, errs6 := buildSpool(raw.Spool)
	errs = append(errs, errs6...)
	ui, errs7 := buildUI(raw.UI)
	errs = append(errs, errs7...)
	state, errs8 := buildState(raw.State)
	errs = append(errs, errs8...)
	network := buildNetwork(raw.Network)

	errs = append(errs, checkUIReferences(ui, profiles, destinations)...)

	if len(errs) > 0 {
		return nil, errs
	}
	return &Config{
		Display:      display,
		Scanner:      scanner,
		Pipeline:     pipeline,
		Profiles:     profiles,
		Destinations: destinations,
		Spool:        spool,
		UI:           ui,
		State:        state,
		Network:      network,
	}, nil
}
