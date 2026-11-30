package process

import (
	"context"
	"errors"
	"fmt"
)

// Pipeline is an ordered list of stages. The controller selects the list
// (from the profile and the tool checks) and is responsible for the OCR
// stage and for capture, which never enter this runner.
type Pipeline struct {
	Stages []Stage
	Logger func(msg string) // nil = silent
}

// SkippedStage records one stage that did not run: an unavailable one that
// was never called, or one that failed and left the job unchanged.
type SkippedStage struct {
	Name   string
	Reason string // e.g. "not available", "apply failed: <err>"
}

// PipelineResult is the outcome of a pipeline run: the (possibly by-reference
// unchanged) page set and the list of stages that did not run.
type PipelineResult struct {
	PageSet PageSet
	Skipped []SkippedStage
}

// Run applies the stages in order, skipping unavailable ones and logging the
// skip. The job continues on a stage error; the error is captured in the
// result and reported, not returned. Programmer errors (a nil stage, a
// *ContractError from a stage) propagate. A nil/cancelled context aborts.
func (p *Pipeline) Run(ctx context.Context, in PageSet) (PipelineResult, error) {
	log := func(msg string) {
		if p.Logger != nil {
			p.Logger(msg)
		}
	}
	out := in
	skipped := []SkippedStage{}
	for _, s := range p.Stages {
		if s == nil {
			return PipelineResult{}, &ContractError{Stage: "pipeline", Err: errors.New("nil stage in stage list")}
		}
		if ctx != nil && ctx.Err() != nil {
			return PipelineResult{}, ctx.Err()
		}
		if !s.Available() {
			skipped = append(skipped, SkippedStage{Name: s.Name(), Reason: "not available"})
			log(fmt.Sprintf("pipeline: stage %s skipped (not available)", s.Name()))
			continue
		}
		next, err := s.Apply(ctx, out)
		if err != nil {
			var ce *ContractError
			if errors.As(err, &ce) {
				return PipelineResult{}, err
			}
			skipped = append(skipped, SkippedStage{Name: s.Name(), Reason: fmt.Sprintf("apply failed: %s", err)})
			log(fmt.Sprintf("pipeline: stage %s skipped: %s", s.Name(), err))
			continue
		}
		out = next
	}
	return PipelineResult{PageSet: out, Skipped: skipped}, nil
}
