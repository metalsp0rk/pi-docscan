package process

import (
	"math"
	"testing"
)

// Issue #60: the deskew ± search range is a real knob — a page tilted
// past the range is honestly left alone (no "finding" tilts it was not
// asked to look for), and the default range still fixes it.

func TestDeskewWithRangeBoundsTheSearch(t *testing.T) {
	base := makeTextPage(400, 500, 3, 9, 0.05)
	tilted := rotateImage(base, 8)

	narrow, err := DeskewWith(tilted, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if narrow.Changed || narrow.Angle != 0 {
		t.Fatalf("a ±2° range must leave an 8° tilt alone: angle=%v changed=%v", narrow.Angle, narrow.Changed)
	}

	full, err := DeskewWith(tilted, 0, nil) // 0 = the default range
	if err != nil {
		t.Fatal(err)
	}
	if !full.Changed || math.Abs(full.Angle+8) > 1.5 {
		t.Fatalf("the default range must find the 8° tilt: angle=%v changed=%v", full.Angle, full.Changed)
	}

	wide, err := DeskewWith(tilted, 15, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !wide.Changed || math.Abs(wide.Angle+8) > 1.5 {
		t.Fatalf("±15° must also find it: angle=%v changed=%v", wide.Angle, wide.Changed)
	}
}

func TestSelectStagesCarriesTheKnobs(t *testing.T) {
	st := SelectStages(StageSelection{
		Resolution: 300, Deskew: true, Sharpen: true,
		DeskewAngleRange: 5, SharpenAmount: 0.6,
	}, true, nil)
	if len(st) != 3 {
		t.Fatalf("stages = %d", len(st))
	}
	ds, ok := st[0].(DeskewStage)
	if !ok || ds.AngleRange != 5 {
		t.Fatalf("deskew stage knobs lost: %+v", st[0])
	}
	ss, ok := st[1].(SharpenStage)
	if !ok || ss.Amount != 0.6 {
		t.Fatalf("sharpen stage knobs lost: %+v", st[1])
	}

	// Zero means "default", made explicit at selection time.
	st2 := SelectStages(StageSelection{Resolution: 300, Sharpen: true}, true, nil)
	ss2 := st2[0].(SharpenStage)
	if ss2.Amount != SharpenDefaultAmount {
		t.Fatalf("zero amount must select the default: %v", ss2.Amount)
	}
}
