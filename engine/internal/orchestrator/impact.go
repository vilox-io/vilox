package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// ImpactFileRun collects current test identities without acquiring devices.
// Selection is explicit: an empty result must never expand to the full matrix.
func (o *Orchestrator) ImpactFileRun(ctx context.Context, workspace, runID string, includeWorkspace bool) (contracts.RunImpact, error) {
	out := contracts.RunImpact{
		RunID: runID, Cases: []string{}, DeviceIDs: []string{},
		Cells: []contracts.RunCellRef{}, Items: []contracts.ImpactItem{},
	}
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return out, err
	}
	run, err := rundir.Open(w.Root, runID)
	if err != nil {
		return out, err
	}
	record := run.Record()
	if !rundir.Terminal(record.Status) {
		return out, errors.New("RUN_NOT_FINISHED")
	}
	if record.SourceRunID != "" {
		return out, errors.New("RUN_IMPACT_REQUIRES_LOCAL_RUN")
	}
	out.App = contracts.RunApp(record.App)
	out.Scene, _ = record.Scene["name"].(string)
	paths := []string{}
	entries := map[string]bool{}
	root, err := os.OpenRoot(w.Root)
	if err != nil {
		return out, err
	}
	defer root.Close()
	for _, item := range record.Cases {
		if !fs.ValidPath(item.Path) || item.Path == "." {
			return out, errors.New("RUN_IMPACT_SOURCE_UNAVAILABLE")
		}
		if item.AppID != "" {
			if out.AppID != "" && out.AppID != item.AppID {
				return out, errors.New("RUN_IMPACT_MULTIPLE_APPS")
			}
			out.AppID = item.AppID
		}
		if entries[item.Path] {
			continue
		}
		entries[item.Path] = true
		if _, err := root.Stat(item.Path); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return out, err
		}
		paths = append(paths, item.Path)
	}
	if out.AppID == "" {
		out.AppID = w.AppID
	}
	if includeWorkspace {
		files, err := o.ListCases(ctx, workspace)
		if err != nil {
			return out, err
		}
		for _, file := range files {
			if !entries[file.Path] && (file.AppID == out.AppID || file.PackageID == "") {
				paths = append(paths, file.Path)
			}
		}
	}
	inputs, err := inspectRunInputs(ctx, w.Root, run)
	if err != nil {
		return out, err
	}
	var current []rundir.Case
	var definition workersup.Definition
	if len(paths) > 0 {
		selections, files, err := resolveRunCases(w.Root, paths)
		if err != nil {
			return out, err
		}
		definition, err = o.Collect(ctx, workspace, files, nil, "")
		if err != nil {
			return out, err
		}
		defer o.Workers.ReleaseDefinition(definition)
		current, err = runCasesForManifest(w.Root, definition.Manifest, selections)
		if err != nil {
			return out, err
		}
	}
	return planImpact(out, run, current, definition.Manifest, inputs), nil
}

// A previous run may have selected a single test in a larger file. The frozen
// Worker manifest distinguishes pre-existing siblings from new registrations.
func registeredBefore(run *rundir.Run) map[string]bool {
	raw, err := os.ReadFile(rundir.InputsSnapshotPath(run.Dir()))
	var snapshot workersup.Snapshot
	if err != nil || json.Unmarshal(raw, &snapshot) != nil {
		return nil
	}
	known := map[string]bool{}
	for _, test := range snapshot.Manifest {
		known[test.File+"#"+test.TestID] = true
	}
	return known
}

func planImpact(out contracts.RunImpact, run *rundir.Run, current []rundir.Case, tests []workersup.ManifestTest, inputs map[string]contracts.InputComparison) contracts.RunImpact {
	record := run.Record()
	matrix := rundir.Matrix(record, run.Results())
	previous := map[rundir.CellRef]rundir.CellResult{}
	selectedBefore := map[string]bool{}
	for _, row := range matrix {
		previous[rundir.CellRef{CaseID: row.CaseID, DeviceID: row.DeviceID}] = row
		selectedBefore[row.CaseID] = true
	}
	registered := registeredBefore(run)
	manifest := map[string]workersup.ManifestTest{}
	for _, test := range tests {
		manifest[test.TestID] = test
	}
	available := map[string]bool{}
	chosenDevices := map[string]bool{}
	for _, item := range current {
		if item.TestID == "" || (item.AppID != "" && item.AppID != out.AppID) {
			continue
		}
		available[item.CaseID] = true
		chosenCase := false
		if !selectedBefore[item.CaseID] && registered[item.CaseID] {
			continue
		}
		for _, id := range record.Devices {
			ref := rundir.CellRef{CaseID: item.CaseID, DeviceID: id}
			row, exists := previous[ref]
			if !exists && selectedBefore[item.CaseID] {
				continue
			}
			choice := contracts.ImpactItem{CaseID: item.CaseID, DeviceID: id, Title: item.Title, Paths: []string{}, Reasons: []string{}}
			device, known := snapshotDevice(record.Plan, id)
			deviceKnown := known && device.Kind != "" && device.Kind != "unknown" && device.Platform != ""
			target := contracts.Device{Platform: device.Platform, Kind: device.Kind}
			if deviceKnown && !runTestApplies(manifest[item.TestID], target) {
				choice.Reasons = []string{"notApplicable"}
			} else {
				markImpact(&choice, row, exists, inputs[item.Path], deviceKnown)
			}
			out.Items = append(out.Items, choice)
			if choice.Selected {
				out.Cells = append(out.Cells, contracts.RunCellRef(ref))
				if !chosenCase {
					out.Cases = append(out.Cases, item.CaseID)
					chosenCase = true
				}
				if !chosenDevices[id] {
					out.DeviceIDs = append(out.DeviceIDs, id)
					chosenDevices[id] = true
				}
			}
		}
	}
	for _, row := range matrix {
		if !available[row.CaseID] {
			out.Items = append(out.Items, contracts.ImpactItem{CaseID: row.CaseID, DeviceID: row.DeviceID, Title: row.Title, Reasons: []string{"removed"}, Paths: []string{}})
		}
	}
	return out
}

func markImpact(choice *contracts.ImpactItem, row rundir.CellResult, exists bool, inputs contracts.InputComparison, deviceKnown bool) {
	if !exists {
		choice.Reasons = append(choice.Reasons, "added")
	} else {
		if inputs.Source == "changed" {
			choice.Reasons = append(choice.Reasons, "source")
		}
		if inputs.Dependencies == "changed" {
			choice.Reasons = append(choice.Reasons, "dependency")
		}
		choice.Paths = append(choice.Paths, inputs.ChangedPaths...)
		choice.Paths = append(choice.Paths, inputs.UnknownPaths...)
		if rundir.NeedsRerun(row.Status) && row.Status != rundir.StatusUnverified {
			choice.Reasons = append(choice.Reasons, "previousFailure")
		}
		missingInput := inputs.Source == "" || inputs.Source == "unknown" || inputs.Dependencies == "unknown" || len(inputs.UnknownPaths) > 0
		missingVerdict := row.EvidenceIncomplete || row.Status == rundir.StatusUnverified || row.Status == rundir.StatusCancelled || row.Status == rundir.StatusSkipped
		if !deviceKnown || missingInput || missingVerdict {
			choice.Reasons = append(choice.Reasons, "unverified")
		}
	}
	choice.Selected = len(choice.Reasons) > 0
	if !choice.Selected {
		choice.Reasons = []string{"unchanged"}
	}
}
