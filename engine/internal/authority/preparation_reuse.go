package authority

import (
	"context"
	"errors"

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
	apps := append([]string{contracts.AppID(policy.Apps, device.Platform, device.Kind)}, policy.AllowedApps[device.Platform]...)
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
	if device.PreparationID == "" {
		return nil, nil
	}
	var observed contracts.PreparationRecord
	if _, err := a.Store.Get(ctx, "preparation", device.PreparationID, &observed); err != nil {
		return nil, err
	}
	if observed.State != "completed" {
		return nil, nil
	}
	record, err := a.completedPreparationBinding(ctx, device)
	if err != nil {
		if errors.Is(err, errPreparationMustResolve) {
			return nil, nil
		}
		return nil, err
	}
	if requested.WorkspaceID != record.WorkspaceID {
		return nil, nil
	}
	var workspace contracts.Workspace
	if _, err = a.Store.Get(ctx, "workspace", requested.WorkspaceID, &workspace); err != nil {
		return nil, err
	}
	if contracts.AppID(workspace.Apps, device.Platform, device.Kind) != providers.Parameter(record, "app") {
		return nil, nil
	}
	expected := map[string]bool{}
	for _, app := range providers.AllowedApps(record) {
		expected[app] = true
	}
	apps := append([]string{contracts.AppID(workspace.Apps, device.Platform, device.Kind)}, workspace.AllowedApps[device.Platform]...)
	apps = append(apps, providers.SystemConfigurationApps(device.Platform)...)
	apps = append(apps, providers.SystemDialogApps(device.Platform)...)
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
	if !sameControlConnection(device, current) || RequireControl(current) != nil {
		return nil, nil
	}
	return &providers.Prepared{Device: current, BindingProof: record.BindingProof, Resources: record.Resources}, nil
}
