package orchestrator

import (
	"context"
	"sort"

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
	result.Assets, err = qualityAssets(ctx, w.Root, files, runs)
	return result, err
}

type assetKey struct {
	appID, path string
}

// Compare each path only with its most recent execution in the selected
// window. A later run of an unrelated case cannot change the asset's verdict.
func qualityAssets(ctx context.Context, root string, files []CaseSummary, runs []*rundir.Run) ([]contracts.QualityAsset, error) {
	assets := map[assetKey]contracts.QualityAsset{}
	// A loose file can register tests for different applications. Its listing
	// default is a launch choice, not evidence that the file belongs to it.
	current := make(map[string]CaseSummary, len(files))
	covered := make(map[string]bool)
	for _, file := range files {
		current[file.Path] = file
		if !file.declaredApp {
			continue
		}
		key := assetKey{file.AppID, file.Path}
		assets[key] = contracts.QualityAsset{AppID: key.appID, Path: key.path, State: "unseen", Verified: file.Verified}
	}
	for _, run := range runs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		record := run.Record()
		keys := map[string]assetKey{}
		counts := map[assetKey]int64{}
		for _, item := range record.Cases {
			key := assetKey{item.AppID, item.Path}
			if assets[key].RunID != "" {
				continue
			}
			keys[item.CaseID] = key
			counts[key]++
		}
		if len(keys) == 0 {
			continue
		}
		rows := map[assetKey][]rundir.CellResult{}
		for _, cell := range rundir.Matrix(record, run.Results()) {
			if key, ok := keys[cell.CaseID]; ok {
				rows[key] = append(rows[key], cell)
			}
		}
		inputs, err := inspectRunInputs(ctx, root, run)
		if err != nil {
			return nil, err
		}
		for key, count := range counts {
			file, exists := current[key.path]
			covered[key.path] = true
			asset := contracts.QualityAsset{
				AppID: key.appID, Path: key.path, RunID: record.RunID,
				Cases: count, Status: rundir.MatrixStatus(rows[key]),
				Verified: file.qualifications[key.appID].verified && (!file.declaredApp || file.AppID == key.appID),
			}
			input := inputs[key.path]
			switch {
			case key.path == "":
				asset.State = "unknown"
			case !exists:
				asset.State = "removed"
			case key.appID == "":
				asset.State = "unknown"
			case file.declaredApp && file.AppID != key.appID:
				asset.State = "changed"
			case input.Source == "changed" || input.Dependencies == "changed":
				asset.State = "changed"
			case input.Source == "unchanged" && input.Dependencies == "unchanged":
				asset.State = "current"
			default:
				asset.State = "unknown"
			}
			assets[key] = asset
		}
	}
	out := make([]contracts.QualityAsset, 0, len(assets))
	for _, file := range files {
		if !file.declaredApp && !covered[file.Path] {
			out = append(out, contracts.QualityAsset{Path: file.Path, State: "unknown", Verified: file.Verified})
		}
	}
	for _, item := range assets {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AppID != out[j].AppID {
			return out[i].AppID < out[j].AppID
		}
		return out[i].Path < out[j].Path
	})
	return out, nil
}
