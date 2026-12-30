package orchestrator

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

type capabilityMatrix struct {
	definition workersup.Definition
	tests      map[string]workersup.ManifestTest
	cases      []rundir.Case
	devices    []contracts.Device
	selected   cellSet
}

func (matrix capabilityMatrix) freeze(manager extensions.Manager, selection extensions.WorkspaceSelection) ([]contracts.ProviderSnapshot, error) {
	plan, err := newCapabilityPlan(manager, selection, matrix.definition)
	if err != nil {
		return nil, err
	}
	for _, device := range matrix.devices {
		for _, item := range matrix.cases {
			test, ok := matrix.tests[item.TestID]
			if ok && matrix.selected.includes(item.CaseID, device.DeviceID) && runTestApplies(test, device) {
				plan.include(test, device.Platform)
			}
		}
	}
	return plan.snapshots, nil
}

// Resolve once for each capability actually reachable in the selected matrix.
// Optional branches also freeze missing providers so later installs cannot
// change the outcome of an in-flight run.
type capabilityPlan struct {
	manager   extensions.Manager
	selection extensions.WorkspaceSelection
	projects  []contracts.ProjectProvider
	snapshots []contracts.ProviderSnapshot
}

func newCapabilityPlan(manager extensions.Manager, selection extensions.WorkspaceSelection, definition workersup.Definition) (*capabilityPlan, error) {
	plan := &capabilityPlan{manager: manager, selection: selection}
	if selected := definition.Config["selectedProject"]; selected != nil {
		raw, err := json.Marshal(selected)
		if err != nil {
			return nil, err
		}
		var project contracts.AuthorProject
		if err = json.Unmarshal(raw, &project); err != nil {
			return nil, err
		}
		plan.projects = project.Providers
	}
	return plan, nil
}

func (plan *capabilityPlan) include(test workersup.ManifestTest, platform string) {
	for _, need := range test.Capabilities {
		if need.Platform != "" && need.Platform != platform {
			continue
		}
		if _, found := snapshotFor(plan.snapshots, need.ID); found {
			continue
		}
		var policy contracts.ProjectProvider
		for _, project := range plan.projects {
			if project.ID == need.ID {
				policy = project
				break
			}
		}
		plan.snapshots = append(plan.snapshots, plan.manager.ResolveProvider(plan.selection, need.ID, policy))
	}
}

func snapshotFor(providers []contracts.ProviderSnapshot, id string) (contracts.ProviderSnapshot, bool) {
	for _, p := range providers {
		if p.ID == id {
			return p, true
		}
	}
	return contracts.ProviderSnapshot{}, false
}

func providerProblem(providers []contracts.ProviderSnapshot, need contracts.CapabilityRequirement) string {
	p, found := snapshotFor(providers, need.ID)
	switch {
	case !found:
		return "PROVIDER_NOT_BOUND"
	case p.Problem != "":
		return p.Problem
	case p.Version != need.Version:
		return "PROVIDER_VERSION_MISMATCH"
	case need.MatchRange && !p.MatchRange:
		return "PROVIDER_MATCH_RANGE_UNSUPPORTED"
	}
	return ""
}

func checkCapabilities(providers []contracts.ProviderSnapshot, test workersup.ManifestTest, platform string, report func(string, string, string)) string {
	blocked := ""
	for _, need := range test.Capabilities {
		if need.Platform != "" && need.Platform != platform {
			continue
		}
		problem := providerProblem(providers, need)
		if problem == "" {
			continue
		}
		level := "warning"
		if !need.Dynamic {
			level = "blocked"
			if blocked == "" {
				blocked = problem
			}
		}
		if report != nil {
			report(need.ID, problem, level)
		}
	}
	return blocked
}

func (o *Orchestrator) capabilityCall(ctx context.Context, c *cellRun, params map[string]any) stepOutcome {
	var request contracts.AttemptCapabilityParams
	if err := decodeOperationParams(params, &request); err != nil {
		return stepOutcome{Err: err}
	}
	out := stepOutcome{Target: request.ID, SkipEvidence: true}
	out.CapabilityFacts = map[string]any{"id": request.ID, "version": request.Version, "matchRange": request.MatchRange}
	for _, key := range []string{"observationId", "evidenceId", "region", "options"} {
		if v, ok := request.Input[key]; ok {
			out.CapabilityFacts[key] = v
		}
	}
	declared := false
	for _, need := range c.test.Capabilities {
		if need.ID == request.ID && need.Version == request.Version && (need.Platform == "" || need.Platform == c.device.Platform) {
			declared = true
			break
		}
	}
	if !declared {
		out.Err = errors.New("CAPABILITY_NOT_DECLARED")
		return out
	}
	pixels, err := o.capabilityFrame(ctx, c, request.Input)
	if err != nil {
		out.Err = err
		return out
	}
	size, err := png.DecodeConfig(bytes.NewReader(pixels))
	if err != nil {
		out.Err = errors.New("CAPABILITY_SCREENSHOT_INVALID")
		return out
	}
	out.CapabilityPixels = pixels
	out.CapabilityFacts["width"] = size.Width
	out.CapabilityFacts["height"] = size.Height
	bindings, err := rundir.ReadBindings(c.workspace.Root, c.runID)
	if err != nil {
		out.Err = err
		return out
	}
	need := contracts.CapabilityRequirement{ID: request.ID, Version: request.Version, MatchRange: request.MatchRange}
	if problem := providerProblem(bindings.Providers, need); problem != "" {
		out.CapabilityBlocked = true
		out.Err = errors.New(problem)
		return out
	}
	p, _ := snapshotFor(bindings.Providers, request.ID)
	out.Target = request.ID + " · " + p.PluginID + "@" + p.Entry.Version + "/" + p.Action
	manager := extensions.Manager{WorkspaceID: c.workspaceID, Root: o.Store.Root, WorkspaceStore: o.Store, Kind: "cli", ExpectedPackageDigest: p.Entry.PackageDigest}
	plugin, action, err := manager.VerifyProvider(p)
	if err != nil {
		out.CapabilityBlocked = true
		out.Err = err
		return out
	}
	input := copyActionInput(request.Input)
	if _, ok := input["screenshot"]; !ok {
		input["screenshot"] = base64.StdEncoding.EncodeToString(pixels)
	}
	input["parameters"] = p.Parameters
	input["matchRange"] = request.MatchRange
	out.CapabilityFacts["pluginId"] = p.PluginID
	out.CapabilityFacts["packageDigest"] = p.Entry.PackageDigest
	out.CapabilityFacts["modelDigest"] = p.ModelDigest
	out.Value, out.Err = o.InvokePluginAction(ctx, manager, plugin, action, input, c.device, c.appID, &bindings, contracts.RunApp{})
	if out.Err != nil {
		return out
	}
	schema := "VisionTemplateResult"
	if request.ID == "vision.ocr" {
		schema = "VisionOCRResult"
	}
	if err := contracts.Validate(schema, out.Value); err != nil {
		out.Value = nil
		out.Err = errors.New("CAPABILITY_RESULT_INVALID")
		return out
	}
	if result, ok := out.Value.(map[string]any); ok {
		if matches, ok := result["matches"].([]any); ok {
			out.CapabilityFacts["matches"] = matches
		}
		if items, ok := result["items"].([]any); ok {
			boxes := make([]map[string]any, 0, len(items))
			for _, item := range items {
				if row, ok := item.(map[string]any); ok {
					boxes = append(boxes, map[string]any{"bounds": row["bounds"], "confidence": row["confidence"]})
				}
			}
			out.CapabilityFacts["boxes"] = boxes
		}
	}
	return out
}

func (o *Orchestrator) capabilityFrame(ctx context.Context, c *cellRun, input map[string]any) ([]byte, error) {
	ref := getString(input, "evidenceId")
	observation := getString(input, "observationId")
	if ref == "" {
		if observation != "" {
			return nil, errors.New("CAPABILITY_OBSERVATION_MISMATCH")
		}
		return base64.StdEncoding.DecodeString(getString(input, "screenshot"))
	}
	if _, hasBytes := input["screenshot"]; hasBytes || !c.hasEvidence(ref) {
		return nil, errors.New("CAPABILITY_EVIDENCE_OUT_OF_SCOPE")
	}
	if observation != "" {
		stored, err := c.storedObservation(observation)
		if err != nil || stored.ScreenshotRef != ref {
			return nil, errors.New("CAPABILITY_OBSERVATION_MISMATCH")
		}
	}
	data, _, err := o.Evidence.ReadOwned(ctx, ref, c.workspaceID)
	return data, err
}
