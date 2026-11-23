package authority

import (
	"context"
	"errors"
	"os"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// A connection can serve another workspace only when its prepared native App
// scope already covers that workspace's effective policy. Ownership of setup
// effects is separate; switching workspace never expands the native scope.
func (a *Authority) requirePreparedAppScope(ctx context.Context, device contracts.Device, policy contracts.Workspace) error {
	record, err := a.completedPreparationBinding(ctx, device)
	if err != nil {
		return err
	}
	allowed := providers.AllowedApps(record)
	apps := append([]string{policy.Apps[device.Platform]}, policy.AllowedApps[device.Platform]...)
	for _, app := range apps {
		if app != "" && !containsString(allowed, app) {
			return &Error{Code: "NATIVE_APP_SCOPE_PREPARATION_REQUIRED", NotAdmitted: true, Settlement: "not_sent"}
		}
	}
	return nil
}

// Reuse is decided from the current source, package and workspace. Temporary
// transport handles are never the reason to reinstall an already healthy app.
func (a *Authority) currentPreparation(ctx context.Context, id string, requested providers.Preparation) (*providers.Prepared, error) {
	device, err := a.Device(ctx, id)
	if err != nil {
		return nil, err
	}
	adapter := a.providers[device.Platform]
	if adapter == nil {
		return nil, errors.New("PROVIDER_UNAVAILABLE")
	}
	if validator, ok := adapter.(providers.PreparationTransportValidator); ok {
		if err := validator.ValidatePreparationTransport(ctx, device, requested); err != nil {
			return nil, err
		}
	}
	if device.PreparationID == "" || device.Fenced {
		return nil, nil
	}
	record, err := a.completedPreparationBinding(ctx, device)
	if err != nil {
		return nil, err
	}
	if requested.WorkspaceID != record.WorkspaceID {
		return nil, nil
	}
	var workspace contracts.Workspace
	if _, err = a.Store.Get(ctx, "workspace", requested.WorkspaceID, &workspace); err != nil {
		return nil, err
	}
	if workspace.Apps[device.Platform] != providers.Parameter(record, "app") {
		return nil, nil
	}
	expected := map[string]bool{}
	for _, app := range providers.AllowedApps(record) {
		expected[app] = true
	}
	apps := append([]string{workspace.Apps[device.Platform]}, workspace.AllowedApps[device.Platform]...)
	apps = append(apps, providers.SystemConfigurationApps(device.Platform)...)
	actual := map[string]bool{}
	for _, app := range apps {
		actual[app] = true
	}
	if len(actual) != len(expected) {
		return nil, nil
	}
	for app := range actual {
		if !expected[app] {
			return nil, nil
		}
	}
	match, err := adapter.PreparationArtifactsMatch(ctx, record, requested)
	if err != nil || !match {
		return nil, err
	}
	if requested.TeamID != "" && requested.TeamID != providers.Parameter(record, "teamId") {
		return nil, nil
	}
	if _, err = a.probeControl(ctx, device, true); err != nil {
		return nil, err
	}
	current, err := a.Device(ctx, id)
	if err != nil {
		return nil, err
	}
	if !sameControlConnection(device, current) || current.Fenced || RequireControl(current) != nil {
		return nil, nil
	}
	return &providers.Prepared{Device: current, BindingProof: record.BindingProof, Resources: record.Resources}, nil
}

// An idle source can be replaced or restarted without presenting internal
// resource IDs to the user. Unknown input and active holds still keep ownership.
// This is the only path that accepts a non-completed binding: a prior closure
// that stopped in closing/needs_attention/resources_closed can only be retired
// here, never reused. Stop exclusion is enforced under the device lane by
// closePreparation (stopsInFlight) and by Stop (preparation call closing).
func (a *Authority) retireIdlePreparation(ctx context.Context, id string, requested *providers.Preparation) error {
	device, err := a.Device(ctx, id)
	if err != nil {
		return err
	}
	if device.PreparationID == "" || device.HoldID != "" || device.ActiveInputID != "" {
		return nil
	}
	record, err := a.idlePreparationBinding(ctx, device)
	if err != nil {
		return err
	}
	if requested.Artifact == "" {
		requested.Artifact = providers.Parameter(record, "artifact")
	}
	if requested.TestArtifact == "" {
		requested.TestArtifact = providers.Parameter(record, "testArtifact")
	}
	for _, path := range []string{requested.Artifact, requested.TestArtifact} {
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("NATIVE_ARTIFACT_FILE_REQUIRED")
		}
	}
	if validator, ok := a.providers[device.Platform].(providers.PreparationTransportValidator); ok {
		if err := validator.ValidatePreparationTransport(ctx, device, *requested); err != nil {
			return err
		}
	}
	_, err = a.closePreparation(ctx, record.WorkspaceID, record.PreparationID, preparationClosure{}, map[string]bool{}, nil)
	return err
}

// Retirement-only binding check. It proves the record still describes this
// exact native binding (same identity, boot and connection generation) in a
// state that owns effects but is not in use. Never use it for reuse/admission.
func (a *Authority) idlePreparationBinding(ctx context.Context, d contracts.Device) (contracts.PreparationRecord, error) {
	var record contracts.PreparationRecord
	if d.PreparationID == "" {
		return record, errors.New("PREPARATION_MUST_BE_RESOLVED")
	}
	if _, err := a.Store.Get(ctx, "preparation", d.PreparationID, &record); err != nil {
		return record, err
	}
	validState := record.State == "completed" || record.State == "closing" || record.State == "needs_attention" || record.State == "resources_closed"
	candidate := record.CandidateDevice
	if !validState || record.PreparationID != d.PreparationID || record.DeviceID != d.DeviceID || record.WorkspaceID == "" ||
		candidate.PreparationID != record.PreparationID || !sameNativeBindingIdentity(candidate, d) ||
		candidate.BootIdentity != d.BootIdentity || candidate.ConnectionGeneration != d.ConnectionGeneration ||
		record.State == "completed" && record.BindingProof == nil {
		return record, errors.New("PREPARATION_MUST_BE_RESOLVED")
	}
	return record, nil
}
