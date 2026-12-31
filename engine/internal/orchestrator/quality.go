package orchestrator

import (
	"context"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/runanalysis"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

// RunQuality uses local completed matrices. Imported bundles lack verifiable
// provenance and would count copied executions a second time.
func (o *Orchestrator) RunQuality(ctx context.Context, workspace string, limit int) (contracts.RunQuality, error) {
	result := contracts.RunQuality{Unavailable: []string{}}
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return result, err
	}
	summaries, err := rundir.List(w.Root)
	if err != nil {
		return result, err
	}
	runs := make([]*rundir.Run, 0, limit)
	for _, summary := range summaries {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if !rundir.Terminal(summary.Status) {
			continue
		}
		run, err := rundir.Open(w.Root, summary.RunID)
		if err != nil {
			result.Unavailable = append(result.Unavailable, summary.RunID)
			continue
		}
		if run.Record().SourceRunID != "" {
			continue
		}
		runs = append(runs, run)
		if len(runs) == limit {
			break
		}
	}
	files, err := o.ListCases(ctx, workspace)
	if err != nil {
		return result, err
	}
	result.Runs = int64(len(runs))
	samples, err := versionSamples(ctx, runs)
	if err != nil {
		return result, err
	}
	result.Versions = runanalysis.SummarizeVersions(samples)
	inventory := make([]runanalysis.AssetSource, 0, len(files))
	for _, file := range files {
		entry := runanalysis.AssetSource{Path: file.Path, AppID: file.AppID, Declared: file.declaredApp, Verified: file.Verified, Qualifications: map[string]bool{}}
		for id, mark := range file.qualifications {
			entry.Qualifications[id] = mark.verified
		}
		inventory = append(inventory, entry)
	}
	// Only the newest execution of a file for this app needs a comparison
	// with today's workspace. Older entries contribute to versions only.
	seen := map[[2]string]bool{}
	for i, sample := range samples {
		needed := false
		for _, item := range sample.Record.Cases {
			key := [2]string{item.AppID, item.Path}
			if !seen[key] {
				needed = true
				seen[key] = true
			}
		}
		if needed {
			samples[i].Inputs, err = inspectRunInputs(ctx, w.Root, runs[i])
			if err != nil {
				return result, err
			}
		}
	}
	result.Assets = runanalysis.Assets(inventory, samples)
	return result, nil
}
