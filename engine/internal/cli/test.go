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
	CoverageTargets        []contracts.RunCoverageTarget
	Project                string
	Definition             string
	SourceRun              string
	NetworkSessions        map[string]string
	ShardIndex, ShardCount int
	AllowFlaky             bool
	Watch                  bool
	Debug                  bool
	Reporters              []string
}

func ParseTest(args []string) (TestOptions, error) {
	o := TestOptions{Devices: []string{}}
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
		if key == "--allow-flaky" || key == "--watch" || key == "--debug" {
			if assigned {
				return o, usage("%s takes no value", key)
			}
			switch key {
			case "--allow-flaky":
				o.AllowFlaky = true
			case "--watch":
				o.Watch = true
			case "--debug":
				o.Debug = true
			}
			continue
		}
		if key != "--device" && key != "--coverage" && key != "--project" && key != "--definition" && key != "--source-run" && key != "--network-sessions" && key != "--shard" && key != "--reporter" {
			return o, usage("unknown test option: %s", key)
		}
		if key != "--device" && key != "--coverage" && seen[key] {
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
		case "--coverage":
			platform, runtimeKind, ok := strings.Cut(value, ":")
			target := contracts.RunCoverageTarget{Platform: platform, RuntimeKind: runtimeKind}
			if !ok || contracts.Validate("RunCoverageTarget", target) != nil {
				return o, usage("--coverage requires android|ios|harmony:simulator|physical")
			}
			for _, previous := range o.CoverageTargets {
				if previous == target {
					return o, usage("duplicate coverage target: %s", value)
				}
			}
			o.CoverageTargets = append(o.CoverageTargets, target)
		case "--reporter":
			for _, reporter := range strings.Split(value, ",") {
				if reporter != "junit" && reporter != "html" && reporter != "trace" {
					return o, usage("unknown reporter: %s", reporter)
				}
				for _, previous := range o.Reporters {
					if previous == reporter {
						return o, usage("duplicate reporter: %s", reporter)
					}
				}
				o.Reporters = append(o.Reporters, reporter)
			}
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
		case "--source-run":
			o.SourceRun = value
		case "--network-sessions":
			if err := json.Unmarshal([]byte(value), &o.NetworkSessions); err != nil || o.NetworkSessions == nil {
				return o, usage("--network-sessions requires a JSON object mapping device IDs to session IDs")
			}
			for device, session := range o.NetworkSessions {
				if strings.TrimSpace(device) == "" || strings.TrimSpace(session) == "" {
					return o, usage("--network-sessions requires non-empty device IDs and session IDs")
				}
			}
		case "--shard":
			a, b, ok := strings.Cut(value, "/")
			o.ShardIndex, _ = strconv.Atoi(a)
			o.ShardCount, _ = strconv.Atoi(b)
			if !ok || o.ShardIndex < 1 || o.ShardCount < 1 || o.ShardIndex > o.ShardCount {
				return o, usage("--shard requires i/n with 1 <= i <= n")
			}
		}
	}
	if o.Definition != "" && (len(o.Files) > 0 || o.ShardCount > 0 || o.Watch || o.Project != "") {
		return o, usage("--definition cannot be combined with files, --project, --shard or --watch")
	}
	if len(o.CoverageTargets) == 0 {
		return o, usage("test requires explicit --coverage platform:runtimeKind; --device selects candidates, not coverage")
	}
	return o, nil
}

func validateNetworkSessionDevices(devices []string, sessions map[string]string) error {
	for device := range sessions {
		selected := false
		for _, id := range devices {
			selected = selected || id == device
		}
		if !selected {
			return usage("--network-sessions device %q is not selected by --device or --project", device)
		}
	}
	return nil
}

// StartTest freezes the exact collected definition before starting a run. It never
// acquires a device or dispatches a test after a failed collection/selection.
func StartTest(ctx context.Context, c Caller, workspace string, o TestOptions) (json.RawMessage, error) {
	if workspace == "" {
		return nil, usage("--workspace is required for test")
	}
	if o.Definition != "" && o.Project != "" {
		return nil, usage("--definition cannot be combined with --project")
	}
	if len(o.CoverageTargets) == 0 {
		return nil, usage("test requires explicit --coverage platform:runtimeKind; --device selects candidates, not coverage")
	}
	if o.Devices == nil {
		o.Devices = []string{}
	}
	if o.Project == "" {
		if err := validateNetworkSessionDevices(o.Devices, o.NetworkSessions); err != nil {
			return nil, err
		}
	}
	var w contracts.Workspace
	if o.Definition == "" && len(o.Files) == 0 {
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
			params := map[string]any{"entryPoints": o.Files, "config": config}
			if o.Project != "" {
				params["project"] = o.Project
			}
			return c.Call(ctx, "case.collect", workspace, params)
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
		if o.Project != "" {
			selected, err := json.Marshal(definition.Config["selectedProject"])
			if err != nil {
				return nil, errors.New("DEFINITION_RESPONSE_INVALID")
			}
			var project contracts.AuthorProject
			if contracts.DecodeJSON(selected, &project) != nil || project.Name != o.Project {
				return nil, errors.New("DEFINITION_PROJECT_SELECTION_MISMATCH")
			}
			if len(o.Devices) == 0 {
				o.Devices = append([]string{}, project.DeviceIDs...)
			}
			if len(project.DeviceIDs) > 0 {
				for _, device := range o.Devices {
					allowed := false
					for _, declared := range project.DeviceIDs {
						allowed = allowed || declared == device
					}
					if !allowed {
						return nil, usage("device %q is outside project %q deviceIds", device, o.Project)
					}
				}
			}
			if err := validateNetworkSessionDevices(o.Devices, o.NetworkSessions); err != nil {
				return nil, err
			}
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
	params := map[string]any{"definitionHash": hash, "deviceIds": o.Devices, "coverageTargets": o.CoverageTargets, "allowFlaky": o.AllowFlaky}
	if len(o.NetworkSessions) > 0 {
		params["networkSessions"] = o.NetworkSessions
	}
	if o.SourceRun != "" {
		params["sourceRunId"] = o.SourceRun
	}
	if o.Debug {
		params["debug"] = true
	}
	return c.Call(ctx, "run.start", workspace, params)
}
