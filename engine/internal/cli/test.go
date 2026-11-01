// Package cli composes product workflows over the authoritative Engine API.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

type Caller interface {
	Call(context.Context, string, string, map[string]any) (json.RawMessage, error)
}
type UsageError struct{ Message string }

func (e *UsageError) Error() string          { return e.Message }
func usage(format string, args ...any) error { return &UsageError{fmt.Sprintf(format, args...)} }

type TestOptions struct {
	Files                  []string
	Devices                []string
	Project                string
	Definition             string
	ShardIndex, ShardCount int
	AllowFlaky             bool
}

func ParseTest(args []string) (TestOptions, error) {
	o := TestOptions{}
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			o.Files = append(o.Files, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") {
			o.Files = append(o.Files, arg)
			continue
		}
		key, value, assigned := strings.Cut(arg, "=")
		if key == "--allow-flaky" {
			if assigned {
				return o, usage("--allow-flaky takes no value")
			}
			o.AllowFlaky = true
			continue
		}
		if key == "--debug" || key == "--watch" {
			return o, usage("%s is not supported by this Engine/Worker; no test was started", key)
		}
		if key != "--device" && key != "--project" && key != "--definition" && key != "--shard" {
			return o, usage("unknown test option: %s", key)
		}
		if key != "--device" && seen[key] {
			return o, usage("duplicate test option: %s", key)
		}
		seen[key] = true
		if !assigned {
			i++
			if i == len(args) {
				return o, usage("missing value for %s", key)
			}
			value = args[i]
		}
		if value == "" {
			return o, usage("empty value for %s", key)
		}
		switch key {
		case "--device":
			for _, id := range o.Devices {
				if id == value {
					return o, usage("duplicate device: %s", id)
				}
			}
			o.Devices = append(o.Devices, value)
		case "--project":
			o.Project = value
		case "--definition":
			o.Definition = value
		case "--shard":
			a, b, ok := strings.Cut(value, "/")
			o.ShardIndex, _ = strconv.Atoi(a)
			o.ShardCount, _ = strconv.Atoi(b)
			if !ok || o.ShardIndex < 1 || o.ShardCount < 1 || o.ShardIndex > o.ShardCount {
				return o, usage("--shard requires i/n with 1 <= i <= n")
			}
		}
	}
	if o.Project != "" && len(o.Devices) > 0 {
		return o, usage("choose --project or --device")
	}
	if o.Definition != "" && (len(o.Files) > 0 || o.ShardCount > 0) {
		return o, usage("--definition cannot be combined with files or --shard")
	}
	return o, nil
}

// StartTest freezes the exact collected definition before starting a run. It never
// acquires a device or dispatches a test after a failed collection/selection.
func StartTest(ctx context.Context, c Caller, workspace string, o TestOptions) (json.RawMessage, error) {
	if workspace == "" {
		return nil, usage("--workspace is required for test")
	}
	var w contracts.Workspace
	if len(o.Devices) == 0 || o.Definition == "" && len(o.Files) == 0 {
		raw, err := c.Call(ctx, "workspace.list", "", map[string]any{})
		if err != nil {
			return nil, err
		}
		var all []contracts.Workspace
		if json.Unmarshal(raw, &all) != nil {
			return nil, errors.New("WORKSPACE_RESPONSE_INVALID")
		}
		for _, item := range all {
			if item.WorkspaceID == workspace {
				w = item
				break
			}
		}
		if w.WorkspaceID == "" {
			return nil, usage("workspace not found: %s", workspace)
		}
	}
	if len(o.Devices) == 0 {
		if o.Project != "" {
			id := w.Devices[o.Project]
			if id == "" {
				return nil, usage("workspace has no device binding for project %q; configure workspace.devices or pass --device", o.Project)
			}
			o.Devices = []string{id}
		} else {
			return nil, usage("test requires --device or --project")
		}
	}
	hash := o.Definition
	if hash == "" {
		if len(o.Files) == 0 {

			err := filepath.WalkDir(w.Root, func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if entry.IsDir() {
					if entry.Name() == "node_modules" || entry.Name() == ".git" {
						return filepath.SkipDir
					}
					return nil
				}
				if strings.HasSuffix(entry.Name(), ".vilox.ts") {
					relative, err := filepath.Rel(w.Root, path)
					if err != nil {
						return err
					}
					o.Files = append(o.Files, relative)
				}
				return nil
			})
			if err != nil {
				return nil, err
			}

			sort.Strings(o.Files)
			if len(o.Files) == 0 {
				return nil, usage("no *.vilox.ts files found; pass test files explicitly")
			}
		}
		config := map[string]any{}
		collect := func() (json.RawMessage, error) {
			return c.Call(ctx, "case.collect", workspace, map[string]any{"entryPoints": o.Files, "config": config})
		}
		raw, err := collect()
		if err != nil {
			return nil, err
		}
		var definition struct {
			DefinitionHash string `json:"definitionHash"`
			Manifest       []struct {
				TestID string `json:"testId"`
			} `json:"manifest"`
			Config map[string]any `json:"config"`
		}
		if json.Unmarshal(raw, &definition) != nil || definition.DefinitionHash == "" {
			return nil, errors.New("DEFINITION_RESPONSE_INVALID")
		}
		if o.ShardCount > 0 {
			selected := []string{}
			run, _ := definition.Config["run"].(map[string]any)
			allowed := map[string]bool{}
			if ids, ok := run["testIds"].([]any); ok {
				for _, id := range ids {
					value, _ := id.(string)
					allowed[value] = true
				}
			}
			index := 0
			for _, test := range definition.Manifest {
				if len(allowed) > 0 && !allowed[test.TestID] {
					continue
				}
				if index%o.ShardCount == o.ShardIndex-1 {
					selected = append(selected, test.TestID)
				}
				index++
			}
			if len(selected) == 0 {
				return nil, usage("shard %d/%d selects no tests", o.ShardIndex, o.ShardCount)
			}
			selectedRun := map[string]any{}
			for key, value := range run {
				selectedRun[key] = value
			}
			selectedRun["testIds"] = selected
			config["run"] = selectedRun
			raw, err = collect()
			if err != nil {
				return nil, err
			}
			if json.Unmarshal(raw, &definition) != nil || definition.DefinitionHash == "" {
				return nil, errors.New("DEFINITION_RESPONSE_INVALID")
			}
		}
		raw, err = c.Call(ctx, "case.freeze", workspace, map[string]any{"collectionId": definition.DefinitionHash})
		if err != nil {
			return nil, err
		}
		var version struct {
			DefinitionHash string `json:"definitionHash"`
		}
		if json.Unmarshal(raw, &version) != nil || version.DefinitionHash != definition.DefinitionHash {
			return nil, errors.New("DEFINITION_RESPONSE_INVALID")
		}
		hash = version.DefinitionHash
	}
	return c.Call(ctx, "run.start", workspace, map[string]any{"definitionHash": hash, "deviceIds": o.Devices, "allowFlaky": o.AllowFlaky})
}
