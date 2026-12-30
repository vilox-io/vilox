package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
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
	imported, err := run.ImportedOrigin()
	if err != nil {
		return out, err
	}
	if imported {
		return out, errors.New("RUN_IMPACT_REQUIRES_LOCAL_RUN")
	}
	before, err := archivedRegistration(run)
	if err != nil {
		return out, err
	}
	input := currentRunInput(record, before)
	out.Project, out.App, out.Scene = input.Project, input.App, input.Scene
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
	inputs, images, err := compareRunInputs(ctx, w.Root, run)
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
		definition, err = o.Collect(ctx, workspace, files, nil, out.Project)
		if err != nil {
			return out, err
		}
		defer o.Workers.ReleaseDefinition(definition)
		current, err = runCasesForManifest(w.Root, definition.Manifest, selections)
		if err != nil {
			return out, err
		}
	}
	after, err := indexRegistration(definition)
	if err != nil {
		return out, err
	}
	after.images = images
	return planImpact(out, run, current, before, after, inputs), nil
}

// Worker applies project defaults before emitting the manifest. Compare
// effective options per test so a local override can stay unchanged.
type registrationIndex struct {
	images    map[string]bool
	assets    map[string]bool
	project   string
	config    map[string]any
	workspace WorkspaceSnapshot
	assertion time.Duration
	scopes    map[string]any
	tests     map[string]workersup.ManifestTest
}

func indexRegistration(def workersup.Definition) (*registrationIndex, error) {
	index := &registrationIndex{tests: make(map[string]workersup.ManifestTest, len(def.Manifest)), assets: map[string]bool{}}
	for _, name := range def.InputRefs {
		index.assets[path.Clean(name)] = true
	}
	for _, input := range def.ReplayInputs {
		for _, name := range input.Paths {
			index.assets[path.Clean(name)] = true
		}
	}
	if len(def.Manifest) == 0 {
		return index, nil
	}
	project, err := definitionProject(def)
	if err != nil {
		return nil, err
	}
	if project != nil {
		index.project = project.Name
	}
	index.workspace = definitionWorkspaceSnapshot(def)
	// Host membership is unordered. Sort the decoded copy once per registration.
	slices.Sort(index.workspace.CaptureHosts)
	index.config = def.Config
	// The Worker materializes the test budget in Options, but the assertion
	// budget and scope definitions remain in the frozen configuration.
	run, _ := def.Config["run"].(map[string]any)
	timeouts, _ := run["timeouts"].(map[string]any)
	assertion, _ := timeouts["assertion"].(string)
	index.assertion, err = time.ParseDuration(assertion)
	if err != nil || index.assertion <= 0 {
		return nil, errors.New("RUN_IMPACT_INPUTS_UNAVAILABLE")
	}
	index.scopes, err = declaredMockScopes(def.Config)
	if err != nil {
		return nil, err
	}
	for _, test := range def.Manifest {
		id := test.File + "#" + test.TestID
		if _, duplicate := index.tests[id]; duplicate || test.File == "" || test.TestID == "" {
			return nil, errors.New("RUN_IMPACT_INPUTS_UNAVAILABLE")
		}
		index.tests[id] = test
	}
	return index, nil
}

func archivedRegistration(run *rundir.Run) (*registrationIndex, error) {
	raw, err := os.ReadFile(rundir.InputsSnapshotPath(run.Dir()))
	var snapshot workersup.Snapshot
	if err != nil || json.Unmarshal(raw, &snapshot) != nil || len(snapshot.Manifest) == 0 {
		return nil, errors.New("RUN_IMPACT_INPUTS_UNAVAILABLE")
	}
	return indexRegistration(workersup.Definition{Manifest: snapshot.Manifest, Config: snapshot.Config})
}

func (before *registrationIndex) sameOptions(after *registrationIndex, caseID, appID string, device contracts.Device) bool {
	if before == nil || after == nil || before.project != after.project || before.assertion != after.assertion {
		return false
	}
	old, had := before.tests[caseID]
	current, has := after.tests[caseID]
	if !had || !has || before.packageID(appID, device) != after.packageID(appID, device) {
		return false
	}
	// A project's app and reset policy can change on just one platform.
	if old.Options.Reset[device.Platform] != current.Options.Reset[device.Platform] {
		return false
	}
	old.Options.Reset, current.Options.Reset = nil, nil
	// Compare the same effective network inputs used at dispatch. An explicit
	// empty environment suppresses inherited overrides.
	if !slices.Equal(before.workspace.CaptureHosts, after.workspace.CaptureHosts) {
		return false
	}
	old.Options.Network.Environment = before.workspace.networkFor(old)
	current.Options.Network.Environment = after.workspace.networkFor(current)
	if !reflect.DeepEqual(old.Options, current.Options) {
		return false
	}
	scope := old.Options.Network.Scope
	return scope == "" || (before.scopes[scope] != nil && reflect.DeepEqual(before.scopes[scope], after.scopes[scope]))
}

func (index *registrationIndex) packageID(appID string, device contracts.Device) string {
	targets, _ := index.workspace.appTargets(appID)
	return contracts.AppID(targets, device.Platform, device.Kind)
}

func planImpact(out contracts.RunImpact, run *rundir.Run, current []rundir.Case, before, after *registrationIndex, inputs map[string]contracts.InputComparison) contracts.RunImpact {
	record := run.Record()
	matrix := rundir.Matrix(record, run.Results())
	previous := map[rundir.CellRef]rundir.CellResult{}
	selectedBefore := map[string]bool{}
	for _, row := range matrix {
		previous[rundir.CellRef{CaseID: row.CaseID, DeviceID: row.DeviceID}] = row
		selectedBefore[row.CaseID] = true
	}
	available := map[string]bool{}
	chosenDevices := map[string]bool{}
	for _, item := range current {
		if item.TestID == "" || (item.AppID != "" && item.AppID != out.AppID) {
			continue
		}
		available[item.CaseID] = true
		chosenCase := false
		_, registered := before.tests[item.CaseID]
		if !selectedBefore[item.CaseID] && registered {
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
			if deviceKnown && !runTestApplies(after.tests[item.CaseID], target) {
				choice.Reasons = []string{"notApplicable"}
			} else {
				// Older runs did not archive the set of capture targets. Comparing a
				// missing set to today's targets cannot establish configuration drift.
				comparable := registered && deviceKnown && before.workspace.CaptureHosts != nil
				if comparable && !before.sameOptions(after, item.CaseID, out.AppID, target) {
					choice.Reasons = append(choice.Reasons, "options")
				}
				input := inputs[item.Path]
				if deviceKnown {
					input = after.forTest(input, item, device.Platform)
				}
				markImpact(&choice, row, exists, input, comparable)
			}
			out.Items = append(out.Items, choice)
			if choice.Selected {
				out.Cells = append(out.Cells, contracts.RunCellRef(ref))
				if !chosenCase {
					out.Cases = append(out.Cases, item.CaseID)
					chosenCase = true
				}
				chosenDevices[id] = true
			}
		}
	}
	for _, id := range record.Devices {
		if chosenDevices[id] {
			out.DeviceIDs = append(out.DeviceIDs, id)
		}
	}
	for _, row := range matrix {
		if !available[row.CaseID] {
			out.Items = append(out.Items, contracts.ImpactItem{CaseID: row.CaseID, DeviceID: row.DeviceID, Title: row.Title, Reasons: []string{"removed"}, Paths: []string{}})
		}
	}
	return out
}

// The archive carries all images in a package. A static check reads just
// its platform override or the shared file. Direct asset reads and dynamic
// checks keep the conservative file-level comparison.
func (index *registrationIndex) forTest(input contracts.InputComparison, item rundir.Case, platform string) contracts.InputComparison {
	if len(input.ChangedPaths)+len(input.UnknownPaths) == 0 {
		return input
	}
	dir := casepkg.ReferenceDirectory(item.Path)
	if dir == "" || index.images == nil {
		return input
	}
	used := map[string]bool{}
	for _, check := range index.tests[item.CaseID].VisualChecks {
		if check.Platform != "" && check.Platform != platform {
			continue
		}
		if check.Dynamic {
			return input
		}
		if check.Reference == "" {
			continue
		}
		specific, err := casepkg.ReferencePath(item.Path, check.Reference, platform)
		if err != nil {
			return input
		}
		used[specific] = true
		if !check.PlatformOnly && !index.images[specific] {
			shared, _ := casepkg.ReferencePath(item.Path, check.Reference, "")
			used[shared] = true
		}
	}
	filter := func(paths []string) []string {
		kept := make([]string, 0, len(paths))
		for _, name := range paths {
			if path.Dir(name) != dir || !strings.HasSuffix(name, ".png") || used[name] || index.assets[name] {
				kept = append(kept, name)
			}
		}
		return kept
	}
	input.ChangedPaths = filter(input.ChangedPaths)
	input.UnknownPaths = filter(input.UnknownPaths)
	switch {
	case slices.ContainsFunc(input.ChangedPaths, func(name string) bool { return name != item.Path }):
		input.Dependencies = "changed"
	case slices.ContainsFunc(input.UnknownPaths, func(name string) bool { return name != item.Path }):
		input.Dependencies = "unknown"
	default:
		input.Dependencies = "unchanged"
	}
	return input
}

func markImpact(choice *contracts.ImpactItem, row rundir.CellResult, exists bool, inputs contracts.InputComparison, baselineKnown bool) {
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
		if !baselineKnown || missingInput || missingVerdict {
			choice.Reasons = append(choice.Reasons, "unverified")
		}
	}
	choice.Selected = len(choice.Reasons) > 0
	if !choice.Selected {
		choice.Reasons = []string{"unchanged"}
	}
}
