package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/digest"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/runanalysis"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// The same device batches drive inspection, provider resolution and dispatch.
// Capture selection is shared by confirmation, archiving and dispatch.
type runMatrix struct {
	definition   workersup.Definition
	frozen       WorkspaceSnapshot
	tests        map[string]workersup.ManifestTest
	batches      map[string][]*queuedCell
	providers    capabilityPlan
	confirmation contracts.RunConfirmation
}

func (o *Orchestrator) planMatrix(w contracts.Workspace, request RunRequest, definition workersup.Definition, cases []rundir.Case, devices []contracts.Device, reproduce bool) (*runMatrix, error) {
	m := &runMatrix{
		definition:   definition,
		frozen:       definitionWorkspaceSnapshot(definition),
		tests:        make(map[string]workersup.ManifestTest, len(definition.Manifest)),
		batches:      make(map[string][]*queuedCell, len(devices)),
		confirmation: contracts.RunConfirmation{WorkspaceID: w.WorkspaceID, App: request.App, Cells: []contracts.RunCellInput{}},
	}
	project, err := definitionProject(definition)
	if err != nil {
		return nil, err
	}
	if project != nil {
		m.confirmation.Project = project.Name
	}
	if !reproduce {
		m.providers, err = o.currentProviders(w, project)
		if err != nil {
			return nil, err
		}
	}
	for _, test := range definition.Manifest {
		m.tests[test.TestID] = test
	}
	chosen := casesByDevice(cases, request)
	current := executionSnapshot(w)
	for _, device := range devices {
		targets := m.frozen.planDeviceTargets(definition.Config, device, request.App.Path)
		for _, item := range chosen[device.DeviceID] {
			test, collected := m.tests[item.TestID]
			cell := &queuedCell{
				caseItem: item, test: test, deviceID: device.DeviceID, provider: o.Providers[device.Platform],
				collected: collected, applicable: collected && runTestApplies(test, device),
			}
			m.batches[device.DeviceID] = append(m.batches[device.DeviceID], cell)
			input := contracts.RunCellInput{
				CaseID: item.CaseID, DeviceID: device.DeviceID, Platform: device.Platform, Kind: device.Kind,
				AppID: item.AppID, Applicable: cell.applicable,
			}
			if cell.applicable {
				input.Reset = test.Options.Reset[device.Platform]
				cell.target, cell.targetErr = targets.resolveCellTarget(item.AppID, input.Reset)
				input.PackageID, input.Artifact = cell.target.app.PackageID, cell.target.artifact
				if cell.targetErr == nil {
					cell.targetErr = validateCellScope(current, project, device, cell.target)
				}
				input.Capabilities = runanalysis.Requirements(test.Capabilities, device.Platform)
				if !reproduce {
					m.providers.include(input.Capabilities)
				}
			}
			m.confirmation.Cells = append(m.confirmation.Cells, input)
		}
	}
	m.confirmation.Providers = m.providers.snapshots
	return m, nil
}

// Preserve both axis orders without walking the Cartesian product of a sparse request.
func casesByDevice(cases []rundir.Case, request RunRequest) map[string][]rundir.Case {
	out := make(map[string][]rundir.Case, len(request.DeviceIDs))
	if request.Cells == nil {
		for _, id := range request.DeviceIDs {
			out[id] = cases
		}
		return out
	}
	devices := make(map[string][]string, len(cases))
	for _, pair := range request.Cells {
		devices[pair.CaseID] = append(devices[pair.CaseID], pair.DeviceID)
	}
	for _, item := range cases {
		for _, id := range devices[item.CaseID] {
			out[id] = append(out[id], item)
		}
	}
	return out
}

func validateCellScope(current WorkspaceSnapshot, project *contracts.AuthorProject, device contracts.Device, target cellTarget) error {
	if project != nil && project.Platform == device.Platform {
		if pkg, _ := project.Use["app"].(string); pkg != "" && pkg != target.app.PackageID {
			return errors.New("CASE_APPLICATION_CONFLICT")
		}
	}
	pkg, err := current.resolveRunApp(device, target.app.AppID)
	if err != nil {
		return err
	}
	if pkg != target.app.PackageID {
		return errors.New("CASE_APPLICATION_CONFLICT")
	}
	return nil
}

func (m *runMatrix) planCapture(ctx context.Context, scene netplane.ScenePreview, named map[string]map[string][]string) error {
	m.confirmation.Scene = scene.ID
	// Only send the comparison value to the caller. Header overrides and
	// mock bodies stay inside the Engine. Rule order matters, host order does not.
	hosts := slices.Clone(m.frozen.CaptureHosts)
	slices.Sort(hosts)
	scope, err := json.Marshal([]any{hosts, scene.Rules})
	if err != nil {
		return err
	}
	scopeDigest := digest.Hash(scope)
	entryDigests := make(map[string]string, len(named))
	for file, responses := range named {
		rules, err := json.Marshal(scene.NamedRules(responses))
		if err != nil {
			return err
		}
		entryDigests[file] = digest.Hash(rules)
	}
	// Invalid declarations belong to each applicable cell, just like a
	// missing named scope. Keep the rest of the readiness report available.
	scopes, scopeErr := declaredMockScopes(m.definition.Config)
	type reviewedCapture struct {
		capture cellCapture
		digest  string
	}
	plans := make(map[string]reviewedCapture)
	for _, batch := range m.batches {
		for _, cell := range batch {
			if !cell.applicable {
				continue
			}
			key := cell.caseItem.CaseID
			plan, ok := plans[key]
			if !ok {
				capture := cellCapture{err: scopeErr}
				if scopeErr == nil {
					capture = m.frozen.planCellCapture(ctx, scopes, cell.test, scene.Rules)
				}
				input, err := json.Marshal([]any{
					scopeDigest, entryDigests[cell.caseItem.Path], m.frozen.networkFor(cell.test),
					capture.route.UpstreamCADigests, capture.rules, capture.required, capture.requiresDeviceCA,
				})
				if err != nil {
					return err
				}
				plan = reviewedCapture{capture: capture, digest: digest.Hash(input)}
				plans[key] = plan
			}
			cell.capture = plan.capture
		}
	}
	for i, cell := range m.confirmation.Cells {
		if cell.Applicable {
			m.confirmation.Cells[i].CaptureDigest = plans[cell.CaseID].digest
		}
	}
	return nil
}

// Confirmation is an expectation supplied by the caller, never a source of
// execution inputs. A ready-only submission projects the reviewed cell list.
func (m *runMatrix) confirm(reviewed *contracts.RunConfirmation) error {
	if reviewed == nil {
		return nil
	}
	current := m.confirmation
	if reviewed.WorkspaceID != current.WorkspaceID || reviewed.Project != current.Project || reviewed.App != current.App || reviewed.Scene != current.Scene {
		return errors.New("RUN_PREFLIGHT_CHANGED: workspace, project, application build or scene")
	}
	if len(reviewed.Cells) != len(current.Cells) {
		return errors.New("RUN_PREFLIGHT_CHANGED: cell selection")
	}
	for i, cell := range current.Cells {
		old := reviewed.Cells[i]
		if old.CaptureDigest != cell.CaptureDigest {
			return fmt.Errorf("RUN_PREFLIGHT_CHANGED: %s / %s network capture or mock rules", cell.CaseID, cell.DeviceID)
		}
		before := runanalysis.Providers(old.Capabilities, reviewed.Providers)
		after := runanalysis.Providers(cell.Capabilities, current.Providers)
		if changes := runanalysis.Differences(before, after); len(changes) > 0 {
			d := changes[0]
			return fmt.Errorf("RUN_PREFLIGHT_CHANGED: %s / %s %s %s %s -> %s", cell.CaseID, cell.DeviceID, d.CapabilityID, d.Dimension, d.Before, d.After)
		}
		old.Capabilities, cell.Capabilities = nil, nil
		if !reflect.DeepEqual(old, cell) {
			return fmt.Errorf("RUN_PREFLIGHT_CHANGED: %s / %s target %s -> %s, reset %s -> %s", cell.CaseID, cell.DeviceID, old.PackageID, cell.PackageID, old.Reset, cell.Reset)
		}
	}
	return nil
}
