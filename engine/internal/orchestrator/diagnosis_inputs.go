package orchestrator

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// Compare every recorded path once. Device matrices and parameterized tests
// share this work, including the dependency traversal for a given entry.
func inspectRunInputs(ctx context.Context, root string, run *rundir.Run) (map[string]contracts.InputComparison, error) {
	result := map[string]contracts.InputComparison{}
	for _, item := range run.Plan().Cases {
		result[item.Path] = contracts.InputComparison{
			Source: "unknown", Dependencies: "unknown", ChangedPaths: []string{}, UnknownPaths: []string{},
		}
	}
	manifest, err := rundir.ReadInputsManifest(run.Dir())
	if err != nil || len(manifest.Files) == 0 {
		return result, nil
	}
	workspace, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer workspace.Close()
	states := make(map[string]string, len(manifest.Files))
	var differences []string
	for _, file := range manifest.Files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, duplicate := states[file.Path]; duplicate || !fs.ValidPath(file.Path) || file.Path == "." {
			return result, nil
		}
		states[file.Path] = archivedInputState(workspace, file)
		if states[file.Path] != "unchanged" {
			differences = append(differences, file.Path)
		}
	}
	slices.Sort(differences)
	// Only attribute changes to entries reachable through their frozen
	// imports. Unattributed changes (e.g. dynamic resources) stay unknown.
	reachable := map[string]map[string]bool{}
	owned := map[string]bool{}
	if len(differences) > 0 {
		for entry := range result {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if states[entry] == "" {
				continue
			}
			files := archivedDependencies(run, entry)
			reachable[entry] = files
			for name := range files {
				owned[name] = true
			}
		}
	}
	for entry, row := range result {
		if states[entry] == "" {
			continue
		}
		row.Source = states[entry]
		row.Dependencies = "unchanged"
		files := reachable[entry]
		for _, name := range differences {
			if name == entry {
				if row.Source == "changed" {
					row.ChangedPaths = append(row.ChangedPaths, name)
				} else {
					row.UnknownPaths = append(row.UnknownPaths, name)
				}
				continue
			}
			if files != nil && !files[name] && owned[name] {
				continue
			}
			if files[name] && states[name] == "changed" {
				row.ChangedPaths = append(row.ChangedPaths, name)
				row.Dependencies = "changed"
			} else {
				row.UnknownPaths = append(row.UnknownPaths, name)
				if row.Dependencies != "changed" {
					row.Dependencies = "unknown"
				}
			}
		}
		result[entry] = row
	}
	return result, nil
}

func archivedInputState(workspace *os.Root, file rundir.InputsFile) string {
	info, err := workspace.Stat(file.Path)
	if err != nil || !info.Mode().IsRegular() || len(file.SHA256) != 64 {
		return "unknown"
	}
	if info.Size() != file.Size {
		return "changed"
	}
	current, err := workspace.ReadFile(file.Path)
	if err != nil {
		return "unknown"
	}
	if rundir.HashBytes(current) != file.SHA256 {
		return "changed"
	}
	return "unchanged"
}

func archivedDependencies(run *rundir.Run, entry string) map[string]bool {
	archive := rundir.InputsFilePath(run.Dir(), "")
	real, err := filepath.EvalSymlinks(archive)
	if err != nil || real != archive {
		return nil
	}
	collection, err := collectRunInputs(archive, []string{entry}, workersup.Definition{})
	if err != nil {
		return nil
	}
	files := map[string]bool{}
	for _, file := range collection.Files {
		name, err := workspacePath(archive, file.Source)
		if err != nil {
			return nil
		}
		files[name] = true
	}
	return files
}
