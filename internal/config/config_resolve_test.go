package config

import "testing"

func TestResolveProfile(t *testing.T) {
	pipeline := Pipeline{
		Deskew:         false,
		Sharpen:        false,
		OCR:            OCRAuto,
		OCRLanguage:    "eng",
		SkipBlankPages: false,
	}

	t.Run("inherits pipeline defaults", func(t *testing.T) {
		p := Profile{
			Name:       "Letter",
			PageSize:   "letter",
			Mode:       "gray",
			Resolution: 300,
		}
		rp := ResolveProfile(p, pipeline)
		if rp.Deskew != false {
			t.Error("deskew should be false")
		}
		if rp.OCR != OCRAuto {
			t.Errorf("ocr = %q", rp.OCR)
		}
		if rp.OCRLanguage != "eng" {
			t.Errorf("ocr_language = %q", rp.OCRLanguage)
		}
		if rp.SkipBlankPages != false {
			t.Error("skip_blank_pages should be false")
		}
		if rp.Mode != "gray" || rp.PageSize != "letter" || rp.Resolution != 300 {
			t.Errorf("resolved = %+v", rp)
		}
	})

	t.Run("profile overrides pipeline", func(t *testing.T) {
		deskew := true
		sharpen := true
		ocr := OCROn
		skip := true
		lang := "deu"
		p := Profile{
			Name:           "A4",
			PageSize:       "a4",
			Mode:           "color",
			Resolution:     200,
			Deskew:         &deskew,
			Sharpen:        &sharpen,
			OCR:            &ocr,
			OCRLanguage:    &lang,
			SkipBlankPages: &skip,
		}
		rp := ResolveProfile(p, pipeline)
		if rp.Deskew != true {
			t.Error("profile deskew override lost")
		}
		if rp.Sharpen != true {
			t.Error("profile sharpen override lost")
		}
		if rp.OCR != OCROn {
			t.Errorf("ocr = %q", rp.OCR)
		}
		if rp.OCRLanguage != "deu" {
			t.Errorf("ocr_language = %q", rp.OCRLanguage)
		}
		if rp.SkipBlankPages != true {
			t.Error("skip_blank_pages override lost")
		}
	})

	t.Run("profile override beats pipeline default, passes profile fields", func(t *testing.T) {
		pipeline := Pipeline{Deskew: true, Sharpen: true, OCR: OCRAuto, OCRLanguage: "eng", SkipBlankPages: true}
		sharpen := false
		skip := false
		p := Profile{
			Name:           "Photo",
			PageSize:       "photo",
			Mode:           "color",
			Resolution:     300,
			Sharpen:        &sharpen,
			SkipBlankPages: &skip,
		}
		rp := ResolveProfile(p, pipeline)
		if rp.Sharpen != false {
			t.Error("sharpen override lost")
		}
		if rp.SkipBlankPages != false {
			t.Error("skip_blank_pages override lost")
		}
		if rp.Deskew != true {
			t.Error("deskew should inherit pipeline default (true)")
		}
		if rp.OCR != OCRAuto {
			t.Error("ocr should inherit pipeline default (auto)")
		}
	})
}

func TestEffectiveProfile(t *testing.T) {
	cfg := &Config{
		Pipeline: Pipeline{OCR: OCRAuto, OCRLanguage: "eng"},
		Profiles: []Profile{
			{Name: "Letter", PageSize: "letter", Mode: "gray", Resolution: 300},
		},
	}
	rp, ok := cfg.EffectiveProfile("Letter")
	if !ok {
		t.Fatal("expected Letter to resolve")
	}
	if rp.Name != "Letter" {
		t.Errorf("name = %q", rp.Name)
	}
	if _, ok := cfg.EffectiveProfile("Missing"); ok {
		t.Error("missing profile should not resolve")
	}
}

func TestEffectiveDestination(t *testing.T) {
	cfg := &Config{
		Destinations: []Destination{{Name: "Paperless", Type: DestinationPaperless}},
	}
	if _, ok := cfg.EffectiveDestination("Paperless"); !ok {
		t.Error("expected Paperless to resolve")
	}
	if _, ok := cfg.EffectiveDestination("Missing"); ok {
		t.Error("missing destination should not resolve")
	}
}
