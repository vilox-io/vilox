package orchestrator

import (
	"context"
	"sort"

	"github.com/vilox-io/vilox/engine/contracts"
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
	result.Versions = summarizeVersions(runs)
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
	for _, file := range files {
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
			asset, exists := assets[key]
			if !exists {
				asset = contracts.QualityAsset{AppID: key.appID, Path: key.path}
			}
			asset.RunID = record.RunID
			asset.Cases = count
			asset.Status = rundir.MatrixStatus(rows[key])
			input := inputs[key.path]
			switch {
			case key.appID == "" || key.path == "":
				asset.State = "unknown"
			case !exists:
				asset.State = "removed"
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
