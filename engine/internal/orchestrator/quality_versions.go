package orchestrator

import (
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

// versionKey isolates a cell by run ID when the archive cannot name the app,
// platform or the tested build. Identity never falls back to package names or
// file paths: an unknown dimension stays empty and only its own run is grouped.
type versionKey struct {
	runID    string
	appID    string
	platform string
	build    string
	commit   string
}

func versionKeyFor(record rundir.Record, appIDs map[string]string, platforms map[string]string, cell rundir.CellResult) versionKey {
	key := versionKey{
		appID:    appIDs[cell.CaseID],
		platform: platforms[cell.DeviceID],
		build:    record.App.Build,
		commit:   record.App.Commit,
	}
	if key.appID == "" || key.platform == "" || (key.build == "" && key.commit == "") {
		key.runID = record.RunID
	}
	return key
}

// summarizeVersions folds finished runs into one row per declared app version.
// The caller passes runs newest first; each version keeps the first run it
// appears in and counts cells over the aggregate matrix, where a cell's
// repeated attempts already collapsed into a single verdict.
func summarizeVersions(runs []*rundir.Run) []contracts.QualityVersion {
	versions := []contracts.QualityVersion{}
	indexes := map[versionKey]int{}

	for _, run := range runs {
		record := run.Record()
		counted := map[versionKey]bool{}
		appIDs := make(map[string]string, len(record.Cases))
		for _, item := range record.Cases {
			appIDs[item.CaseID] = item.AppID
		}
		platforms := make(map[string]string, len(record.Devices))
		if record.Snapshot != nil {
			for _, device := range record.Snapshot.Devices {
				platforms[device.DeviceID] = device.Platform
			}
		}
		for _, cell := range rundir.Matrix(record, run.Results()) {
			key := versionKeyFor(record, appIDs, platforms, cell)
			idx, exists := indexes[key]
			if !exists {
				idx = len(versions)
				indexes[key] = idx
				versions = append(versions, contracts.QualityVersion{
					AppID:    key.appID,
					Platform: key.platform,
					Build:    key.build,
					Commit:   key.commit,
					LatestAt: record.CreatedAt,
					RunID:    record.RunID,
				})
			}
			if !counted[key] {
				counted[key] = true
				versions[idx].Runs++
			}
			versions[idx].Total++
			switch cell.Status {
			case rundir.StatusPassed:
				versions[idx].Passed++
			case rundir.StatusFailed:
				versions[idx].Failed++
			case rundir.StatusUnstable:
				versions[idx].Unstable++
			case rundir.StatusUnverified:
				versions[idx].Unverified++
			case rundir.StatusSkipped:
				versions[idx].Skipped++
			default:
				versions[idx].Blocked++
			}
			if cell.EvidenceIncomplete {
				versions[idx].Incomplete++
			}
		}
	}
	return versions
}
