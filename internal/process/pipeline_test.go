package process

import (
	"context"
	"errors"
	"image"
	"slices"
	"strings"
	"testing"
)

// recordingStage records calls; availability and a scripted error are
// switchable per instance.
type recordingStage struct {
	name  string
	avail bool
	order *[]string
	err   error
}

func (r *recordingStage) Name() string    { return r.name }
func (r *recordingStage) Available() bool { return r.avail }
func (r *recordingStage) Apply(_ context.Context, in PageSet) (PageSet, error) {
	*r.order = append(*r.order, r.name)
	return in, r.err
}

func flatPages(n int) []*image.RGBA {
	pages := make([]*image.RGBA, n)
	for i := range pages {
		pages[i] = makeFlatPage(120, 160, 0.5)
	}
	return pages
}

func testInput(n int) PageSet {
	return PageSet{
		Pages:      flatPages(n),
		ImagePaths: []string{"pages/001.png", "pages/002.png"},
		Resolution: 300,
		Profile:    "test",
		SpoolDir:   "/spool/job-1",
		JobID:      "job-1",
	}
}

func TestSelectStagesSelection(t *testing.T) {
	tests := []struct {
		name         string
		deskew       bool
		sharpen      bool
		pdfAvailable bool
		want         []string
	}{
		{"both on", true, true, true, []string{"deskew", "sharpen", "pdf"}},
		{"sharpen off", true, false, true, []string{"deskew", "pdf"}},
		{"deskew off", false, true, true, []string{"sharpen", "pdf"}},
		{"both off", false, false, true, []string{"pdf"}},
		{"pdf unavailable", false, false, false, []string{"pdf"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stages := SelectStages(StageSelection{
				Resolution: 300,
				Deskew:     tt.deskew,
				Sharpen:    tt.sharpen,
				PDFTitle:   "t",
			}, tt.pdfAvailable, nil)
			if len(stages) != len(tt.want) {
				t.Fatalf("SelectStages produced %d stages (%s), want %d", len(stages), stageNames(stages), len(tt.want))
			}
			for i, want := range tt.want {
				if stages[i].Name() != want {
					t.Errorf("stage %d = %s, want %s", i, stages[i].Name(), want)
				}
			}
			last := stages[len(stages)-1]
			if last.Name() != "pdf" {
				t.Errorf("last stage = %s, want pdf", last.Name())
			}
			if last.Available() != tt.pdfAvailable {
				t.Errorf("pdf.Available() = %v, want %v", last.Available(), tt.pdfAvailable)
			}
		})
	}
}

func stageNames(stages []Stage) string {
	names := make([]string, 0, len(stages))
	for _, s := range stages {
		names = append(names, s.Name())
	}
	return strings.Join(names, ",")
}

func TestPipelineOrderingAndAvailability(t *testing.T) {
	var order []string
	mk := func(name string, avail bool) Stage {
		return &recordingStage{name: name, avail: avail, order: &order}
	}
	p := Pipeline{Stages: []Stage{mk("deskew", true), mk("sharpen", false), mk("pdf", true)}}
	res, err := p.Run(context.Background(), testInput(1))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"deskew", "pdf"}
	if !slices.Equal(order, want) {
		t.Errorf("stages ran in order %v, want %v (sharpen must not be called)", order, want)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Name != "sharpen" {
		t.Errorf("skipped = %+v, want sharpen recorded", res.Skipped)
	}
}

func TestEmptyStageList(t *testing.T) {
	in := testInput(3)
	res, err := (&Pipeline{}).Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !slices.Equal(res.PageSet.Pages, in.Pages) {
		t.Errorf("pages changed on an empty pipeline")
	}
	if len(res.Skipped) != 0 {
		t.Errorf("skipped = %+v, want none", res.Skipped)
	}
}

func TestSkippedStagesNotCalledAndErrorNotFatal(t *testing.T) {
	var order []string
	boom := errors.New("boom")
	mk := func(name string, err error) Stage {
		return &recordingStage{name: name, avail: true, order: &order, err: err}
	}
	p := Pipeline{Stages: []Stage{mk("deskew", boom), mk("sharpen", nil), mk("pdf", nil)}}
	in := testInput(2)
	res, err := p.Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	// The failed stage is recorded, not fatal; later stages still run.
	if !slices.Equal(order, []string{"deskew", "sharpen", "pdf"}) {
		t.Errorf("applied = %v, want all three", order)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Name != "deskew" ||
		!strings.Contains(res.Skipped[0].Reason, "boom") {
		t.Errorf("skipped = %+v, want deskew with the error reason", res.Skipped)
	}
	// The job continues with the page set unchanged.
	if !slices.Equal(res.PageSet.Pages, in.Pages) {
		t.Errorf("pages changed despite a stage error")
	}
}

func TestContractErrorPropagates(t *testing.T) {
	var order []string
	mk := func(name string) *recordingStage {
		return &recordingStage{name: name, avail: true, order: &order}
	}
	bad := mk("deskew")
	bad.err = &ContractError{Stage: "deskew", Err: errors.New("nil page 0")}
	p := Pipeline{Stages: []Stage{bad, mk("pdf")}}
	_, err := p.Run(context.Background(), testInput(1))
	var ce *ContractError
	if !errors.As(err, &ce) {
		t.Fatalf("Run error = %v, want *ContractError", err)
	}
	// Abort: the later stage never runs.
	if len(order) != 1 || order[0] != "deskew" {
		t.Errorf("applied = %v, want only deskew", order)
	}
}

func TestCancellationAborts(t *testing.T) {
	var order []string
	p := Pipeline{Stages: []Stage{
		&recordingStage{name: "a", avail: true, order: &order},
		&recordingStage{name: "b", avail: true, order: &order},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := p.Run(ctx, testInput(1))
	if err == nil {
		t.Fatalf("Run error = nil, want ctx error")
	}
	if len(order) != 0 {
		t.Errorf("stages applied after cancellation: %v", order)
	}
}

func TestRealPipelineProducesPDFAndPreservesMetadata(t *testing.T) {
	stages := SelectStages(StageSelection{
		Resolution: 300,
		Deskew:     true,
		Sharpen:    false,
		PDFTitle:   "job-1",
	}, true, nil)
	p := Pipeline{Stages: stages}
	in := testInput(2)
	res, err := p.Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Skipped) != 0 {
		t.Fatalf("skipped = %+v, want none", res.Skipped)
	}
	out := res.PageSet
	if len(out.PDF) == 0 {
		t.Fatalf("no PDF produced")
	}
	if !strings.Contains(string(out.PDF), "/Count 2") {
		t.Errorf("PDF does not report 2 pages")
	}
	// Metadata and paths preserved; flat pages left pointer-identical by deskew.
	if out.Resolution != in.Resolution || out.Profile != in.Profile ||
		out.JobID != in.JobID || out.SpoolDir != in.SpoolDir {
		t.Errorf("metadata changed: %+v", out)
	}
	if !slices.Equal(out.ImagePaths, in.ImagePaths) {
		t.Errorf("ImagePaths changed")
	}
	for i := range in.Pages {
		if out.Pages[i] != in.Pages[i] {
			t.Errorf("page %d changed despite being flat", i)
		}
	}
}

func TestPDFStageProducesPDFUnchangedImages(t *testing.T) {
	p := Pipeline{Stages: []Stage{PDFStage{Resolution: 300, Title: "t", Enabled: true}}}
	in := testInput(2)
	res, err := p.Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.PageSet.PDF) == 0 {
		t.Fatal("no PDF produced")
	}
	if len(res.PageSet.Pages) != 2 {
		t.Fatalf("pages = %d, want 2", len(res.PageSet.Pages))
	}
	for i := range in.Pages {
		if res.PageSet.Pages[i] != in.Pages[i] {
			t.Errorf("page %d changed", i)
		}
	}
	if len(res.Skipped) != 0 {
		t.Errorf("skipped = %+v, want none", res.Skipped)
	}
}

func TestProgrammerErrorsPropagate(t *testing.T) {
	nilIn := PageSet{Pages: []*image.RGBA{nil}, Resolution: 300}
	if _, err := (DeskewStage{Enabled: true}).Apply(context.Background(), nilIn); err == nil {
		t.Error("deskew stage: nil page must propagate")
	}
	var ce *ContractError
	if _, err := (DeskewStage{Enabled: true}).Apply(context.Background(), nilIn); err == nil || !errors.As(err, &ce) {
		t.Errorf("deskew stage error = %v, want *ContractError", err)
	}
	if _, err := (SharpenStage{Enabled: true}).Apply(context.Background(), nilIn); err == nil {
		t.Error("sharpen stage: nil page must propagate")
	}
	if _, err := (PDFStage{Resolution: 300, Enabled: true}).Apply(context.Background(), PageSet{Pages: nil}); err == nil {
		t.Error("pdf stage: no pages must propagate")
	}
	if _, err := (PDFStage{Resolution: 0, Enabled: true}).Apply(context.Background(), testInput(1)); err == nil {
		t.Error("pdf stage: invalid resolution must propagate")
	}
}

func TestDeskewStageLeavesFlatPageUnchanged(t *testing.T) {
	page := makeFlatPage(150, 200, 0.5)
	stages := SelectStages(StageSelection{Resolution: 300, Deskew: true}, false, nil)
	p := Pipeline{Stages: stages}
	res, err := p.Run(context.Background(), PageSet{Pages: []*image.RGBA{page}, Resolution: 300})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.PageSet.Pages[0] != page {
		t.Error("flat page was modified by deskew")
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Name != "pdf" {
		t.Errorf("skipped = %+v, want only pdf (unavailable)", res.Skipped)
	}
}
