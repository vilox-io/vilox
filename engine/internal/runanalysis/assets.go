package runanalysis

import (
	"sort"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

type AssetSource struct {
	Path           string
	AppID          string
	Declared       bool
	Verified       bool
	Qualifications map[string]bool
}

type assetKey struct {
	appID, path string
}

// Compare each path only with its most recent execution in the selected
// window. A later run of an unrelated case cannot change the asset's verdict.
func Assets(files []AssetSource, runs []VersionSample) []contracts.QualityAsset {
	assets := map[assetKey]contracts.QualityAsset{}
	// A loose file can register tests for different applications. Its listing
	// default is a launch choice, not evidence that the file belongs to it.
	current := make(map[string]AssetSource, len(files))
	covered := make(map[string]bool)
	for _, file := range files {
		current[file.Path] = file
		if !file.Declared {
			continue
		}
		key := assetKey{file.AppID, file.Path}
		assets[key] = contracts.QualityAsset{AppID: key.appID, Path: key.path, State: "unseen", Verified: file.Verified}
	}
	for _, run := range runs {
		record := run.Record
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
		for _, cell := range run.Cells {
			if key, ok := keys[cell.CaseID]; ok {
				rows[key] = append(rows[key], cell)
			}
		}
		for key, count := range counts {
			file, exists := current[key.path]
			covered[key.path] = true
			asset := contracts.QualityAsset{
				AppID: key.appID, Path: key.path, RunID: record.RunID,
				Cases: count, Status: rundir.MatrixStatus(rows[key]),
				Verified: file.Qualifications[key.appID] && (!file.Declared || file.AppID == key.appID),
			}
			input := run.Inputs[key.path]
			switch {
			case key.path == "":
				asset.State = "unknown"
			case !exists:
				asset.State = "removed"
			case key.appID == "":
				asset.State = "unknown"
			case file.Declared && file.AppID != key.appID:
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
		if !file.Declared && !covered[file.Path] {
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
	return out
}
