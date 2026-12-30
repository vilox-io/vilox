package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// The same device batches drive inspection, provider resolution and dispatch.
// Captures use the preview scene during inspection and the archived scene at start.
type runMatrix struct {
	definition   workersup.Definition
	tests        map[string]workersup.ManifestTest
	batches      map[string][]*queuedCell
	providers    capabilityPlan
	confirmation contracts.RunConfirmation
}

func (o *Orchestrator) planMatrix(w contracts.Workspace, request RunRequest, definition workersup.Definition, cases []rundir.Case, devices []contracts.Device, reproduce bool) (*runMatrix, error) {
	m := &runMatrix{
		definition:   definition,
		tests:        make(map[string]workersup.ManifestTest, len(definition.Manifest)),
		batches:      make(map[string][]*queuedCell, len(devices)),
		confirmation: contracts.RunConfirmation{WorkspaceID: w.WorkspaceID, App: request.App, Scene: request.Scene, Cells: []contracts.RunCellInput{}},
	}
	project, err := definitionProject(definition)
	if err != nil {
		return nil, err
	}
	if project != nil {
		m.confirmation.Project = project.Name
		m.providers.projects = project.Providers
	}
	if !reproduce {
		m.providers.manager = extensions.Manager{Root: o.Store.Root, WorkspaceStore: o.Store, WorkspaceID: w.WorkspaceID, Kind: "cli"}
		m.providers.selection, err = extensions.SelectionFor(w)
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
		targets := planDeviceTargets(definition, device, request.App.Path)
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
				input.Capabilities = requirementsFor(test.Capabilities, device.Platform)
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
		if pkg, _ := project.Use["app"].(string); pkg != "" {
			if pkg != target.app.PackageID {
				return errors.New("CASE_APPLICATION_CONFLICT")
			}
			if !workspaceConfigAppAuthorized(current, device.Platform, device.Kind, pkg) {
				return errors.New("PROJECT_APP_NOT_AUTHORIZED")
			}
			if target.app.AppID == current.AppID {
				return nil
			}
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

func (m *runMatrix) planCapture(ctx context.Context, scene []netplane.Rule) {
	captures := map[string]cellCapture{}
	for _, batch := range m.batches {
		for _, cell := range batch {
			if !cell.applicable {
				continue
			}
			key := cell.caseItem.CaseID
			capture, ok := captures[key]
			if !ok {
				capture = planCellCapture(ctx, m.definition, cell.test, scene)
				captures[key] = capture
			}
			cell.capture = capture
		}
	}
}

func requirementsFor(requirements []contracts.CapabilityRequirement, platform string) []contracts.CapabilityRequirement {
	var relevant []contracts.CapabilityRequirement
	for _, need := range requirements {
		if need.Platform == "" || need.Platform == platform {
			relevant = append(relevant, need)
		}
	}
	return relevant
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
		if !slices.Equal(old.Capabilities, cell.Capabilities) {
			return fmt.Errorf("RUN_PREFLIGHT_CHANGED: %s / %s capability requirements", cell.CaseID, cell.DeviceID)
		}
		old.Capabilities, cell.Capabilities = nil, nil
		if !reflect.DeepEqual(old, cell) {
			return fmt.Errorf("RUN_PREFLIGHT_CHANGED: %s / %s target %s -> %s, reset %s -> %s", cell.CaseID, cell.DeviceID, old.PackageID, cell.PackageID, old.Reset, cell.Reset)
		}
	}
	for _, provider := range current.Providers {
		old, ok := snapshotFor(reviewed.Providers, provider.ID)
		if !ok || !reflect.DeepEqual(old, provider) {
			return fmt.Errorf("RUN_PREFLIGHT_CHANGED: %s provider %s@%s -> %s@%s, check artifact, model and parameters", provider.ID, old.PluginID, old.Entry.Version, provider.PluginID, provider.Entry.Version)
		}
	}
	return nil
}
