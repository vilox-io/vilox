package orchestrator

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

func inspectRunInputs(ctx context.Context, root string, run *rundir.Run) (map[string]contracts.InputComparison, error) {
	inputs, _, err := compareRunInputs(ctx, root, run)
	return inputs, err
}

// Compare every recorded path once. Device matrices and parameterized tests
// share this work, including the dependency traversal for a given entry.
func compareRunInputs(ctx context.Context, root string, run *rundir.Run) (map[string]contracts.InputComparison, map[string]bool, error) {
	result := map[string]contracts.InputComparison{}
	for _, item := range run.Plan().Cases {
		result[item.Path] = contracts.InputComparison{
			Source: "unknown", Dependencies: "unknown", ChangedPaths: []string{}, UnknownPaths: []string{},
		}
	}
	manifest, err := rundir.ReadInputsManifest(run.Dir())
	if err != nil || len(manifest.Files) == 0 {
		return result, nil, nil
	}
	workspace, err := os.OpenRoot(root)
	if err != nil {
		return nil, nil, err
	}
	defer workspace.Close()
	recorded := make(map[string]rundir.InputsFile, len(manifest.Files))
	for _, file := range manifest.Files {
		if _, duplicate := recorded[file.Path]; duplicate || !fs.ValidPath(file.Path) || file.Path == "." {
			return result, nil, nil
		}
		recorded[file.Path] = file
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	archive := rundir.InputsFilePath(run.Dir(), "")
	if real, err := filepath.EvalSymlinks(archive); err != nil || real != archive {
		archive = ""
	}
	selector, _ := run.Plan().Scene["name"].(string)
	scene := sceneInputStates(ctx, root, archive, selector, recorded)
	states := make(map[string]string, len(recorded))
	responseChanges := make(map[string]map[string]bool)
	var differences []string
	for name, file := range recorded {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if _, shared := scene[name]; shared {
			continue
		}
		states[name], responseChanges[name] = archivedInputState(workspace, archive, file)
		if states[name] != "unchanged" {
			differences = append(differences, name)
		}
	}
	// Only attribute changes to entries reachable through their frozen
	// imports. Unattributed changes (e.g. dynamic resources) stay unknown.
	reachable := map[string]inputDependencies{}
	owned := map[string]bool{}
	if len(differences) > 0 {
		// Only static references can be attributed to one entry. Registration
		// reads belong to the whole bundle, including in older snapshots.
		var snapshot workersup.Snapshot
		if data, err := os.ReadFile(rundir.InputsSnapshotPath(run.Dir())); err == nil {
			if json.Unmarshal(data, &snapshot) != nil {
				snapshot.ReplayInputs = nil
			}
		}
		for entry := range result {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			if states[entry] == "" {
				continue
			}
			deps := archivedDependencies(archive, entry, snapshot.ReplayInputs)
			reachable[entry] = deps
			for name := range deps.files {
				owned[name] = true
			}
		}
	}
	// Scene rules are installed for every cell, even when no entry imports
	// them. A scene-only change needs no per-entry dependency traversal.
	for name, state := range scene {
		if state != "unchanged" {
			differences = append(differences, name)
		}
	}
	// A newly created image has no entry in the frozen manifest. It can
	// also replace a previously selected shared image on just one platform.
	entries := make(map[string]bool, len(result))
	for entry := range result {
		entries[entry] = true
	}
	images, imageErr := casepkg.PackageReferences(root, entries)
	added := make(map[string][]string)
	for name := range images {
		if _, exists := recorded[name]; !exists {
			dir := path.Dir(name)
			added[dir] = append(added[dir], name)
		}
	}
	slices.Sort(differences)
	for entry, row := range result {
		if states[entry] == "" {
			continue
		}
		row.Source = states[entry]
		row.Dependencies = "unchanged"
		deps := reachable[entry]
		for _, name := range differences {
			if name == entry {
				if row.Source == "changed" {
					row.ChangedPaths = append(row.ChangedPaths, name)
				} else {
					row.UnknownPaths = append(row.UnknownPaths, name)
				}
				continue
			}
			state, shared := scene[name]
			if !shared && deps.files != nil {
				if recorded[name].Kind == casepkg.KindMock {
					if !deps.usesMock(name, responseChanges[name]) {
						continue
					}
				} else if owned[name] && !deps.files[name] {
					continue
				}
			}
			if state == "changed" || (deps.files[name] && states[name] == "changed") {
				row.ChangedPaths = append(row.ChangedPaths, name)
				row.Dependencies = "changed"
			} else {
				row.UnknownPaths = append(row.UnknownPaths, name)
				if row.Dependencies != "changed" {
					row.Dependencies = "unknown"
				}
			}
		}
		if dir := casepkg.ReferenceDirectory(entry); dir != "" {
			if imageErr != nil {
				row.UnknownPaths = append(row.UnknownPaths, dir)
				if row.Dependencies != "changed" {
					row.Dependencies = "unknown"
				}
			} else if len(added[dir]) > 0 {
				row.ChangedPaths = append(row.ChangedPaths, added[dir]...)
				slices.Sort(row.ChangedPaths)
				row.Dependencies = "changed"
			}
		}
		result[entry] = row
	}
	return result, images, nil
}

// Scene effects apply to every cell. The same file can also supply a
// different response to a named call, which is compared per entry below.
func sceneInputStates(ctx context.Context, root, archive, selector string, recorded map[string]rundir.InputsFile) map[string]string {
	const scenes = "mocks/scenes.json"
	states := map[string]string{scenes: "unchanged"}
	var frozen netplane.ScenePreview
	if file, present := recorded[scenes]; present {
		if archive == "" || len(file.SHA256) != 64 {
			return map[string]string{scenes: "unknown"}
		}
		if _, err := os.Stat(filepath.Join(archive, scenes)); err != nil {
			return map[string]string{scenes: "unknown"}
		}
		var err error
		frozen, err = netplane.InspectRunScene(ctx, archive, selector)
		if err != nil {
			return map[string]string{scenes: "unknown"}
		}
	} else if selector != "" {
		return map[string]string{scenes: "unknown"}
	}
	current, err := netplane.InspectRunScene(ctx, root, selector)
	if err != nil {
		states[scenes] = "unknown"
		for _, source := range frozen.Sources {
			states[source.Path] = "unknown"
		}
		return states
	}
	// Rule order is significant to the proxy. Compare the compiled response,
	// then attribute a change to its selector or the rule that supplied it.
	for i, rule := range frozen.Rules {
		original := frozen.Sources[rule.ID]
		selected, active := current.Sources[rule.ID]
		switch {
		case len(recorded[original.Path].SHA256) != 64:
			states[original.Path] = "unknown"
		case !active:
			states[original.Path], states[scenes] = "changed", "changed"
		case i >= len(current.Rules) || current.Rules[i].ID != rule.ID:
			states[scenes] = "changed"
		case reflect.DeepEqual(rule, current.Rules[i]):
			continue
		case original.ResponseID != selected.ResponseID:
			states[scenes] = "changed"
		default:
			states[original.Path] = "changed"
		}
	}
	for id, source := range current.Sources {
		if _, existed := frozen.Sources[id]; !existed {
			states[source.Path], states[scenes] = "changed", "changed"
		}
	}
	return states
}

func archivedInputState(workspace *os.Root, archive string, file rundir.InputsFile) (string, map[string]bool) {
	info, err := workspace.Stat(file.Path)
	if err != nil || !info.Mode().IsRegular() || len(file.SHA256) != 64 {
		return "unknown", nil
	}
	if info.Size() != file.Size && file.Kind != casepkg.KindMock {
		return "changed", nil
	}
	current, err := workspace.ReadFile(file.Path)
	if err != nil {
		return "unknown", nil
	}
	if rundir.HashBytes(current) == file.SHA256 {
		return "unchanged", nil
	}
	// Named mocks outside the scene are archived verbatim. An edit to
	// whitespace or field order alone leaves the decoded rule unchanged.
	if file.Kind != casepkg.KindMock {
		return "changed", nil
	}
	if archive == "" {
		return "unknown", nil
	}
	frozen, err := os.OpenRoot(archive)
	if err != nil {
		return "unknown", nil
	}
	defer frozen.Close()
	raw, err := frozen.ReadFile(file.Path)
	if err != nil {
		return "unknown", nil
	}
	before, err := netplane.DecodeMockRule(file.Path, raw)
	if err != nil {
		return "unknown", nil
	}
	after, err := netplane.DecodeMockRule(file.Path, current)
	if err != nil {
		return "unknown", nil
	}
	if before.RuleID != after.RuleID || before.Name != after.Name || !reflect.DeepEqual(before.Match, after.Match) {
		return "changed", nil
	}
	// The editor's star, hit count, and response ordering are not used by
	// CompileNamed. A literal selection only depends on its named response.
	prior := make(map[string]contracts.MockResponse, len(before.Responses))
	for _, response := range before.Responses {
		prior[response.Name] = response
	}
	changed := make(map[string]bool)
	for _, response := range after.Responses {
		if !reflect.DeepEqual(prior[response.Name], response) {
			changed[response.Name] = true
		}
		delete(prior, response.Name)
	}
	for name := range prior {
		changed[name] = true
	}
	if len(changed) == 0 {
		return "unchanged", nil
	}
	return "changed", changed
}

type inputDependencies struct {
	files          map[string]bool
	responses      map[string][]string
	unresolvedMock bool
}

func (deps inputDependencies) usesMock(path string, changed map[string]bool) bool {
	if deps.unresolvedMock {
		return true
	}
	if !deps.files[path] {
		return false
	}
	if changed == nil || len(deps.responses[path]) == 0 {
		return true
	}
	return slices.ContainsFunc(deps.responses[path], func(name string) bool {
		return name == "" || changed[name]
	})
}

func archivedDependencies(archive, entry string, replays map[string]contracts.ReplayInputs) inputDependencies {
	if archive == "" {
		return inputDependencies{}
	}
	collection, err := collectRunInputs(archive, []string{entry}, workersup.Definition{ReplayInputs: replays})
	if err != nil {
		return inputDependencies{}
	}
	deps := inputDependencies{files: map[string]bool{}, responses: map[string][]string{}}
	for _, file := range collection.Files {
		name, err := workspacePath(archive, file.Source)
		if err != nil {
			return inputDependencies{}
		}
		deps.files[name] = true
		if len(file.MockResponses) > 0 {
			deps.responses[name] = file.MockResponses
		}
	}
	for _, issue := range collection.AuthorConfirmations {
		if issue.File == "mocks" || strings.HasPrefix(issue.Reason, "dynamic Mock ") {
			deps.unresolvedMock = true
			break
		}
	}
	return deps
}
