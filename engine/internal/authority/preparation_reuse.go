package authority

import (
	"context"
	"errors"
	"os"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// Reuse is decided from the current source, package and workspace. Temporary
// transport handles are never the reason to reinstall an already healthy app.
func (a *Authority) currentPreparation(ctx context.Context, id string, requested providers.Preparation) (*providers.Prepared, error) {
	device, err := a.Device(ctx, id)
	if err != nil {
		return nil, err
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
	for _, artifact := range []struct{ path, key string }{{requested.Artifact, "artifactHash"}, {requested.TestArtifact, "testArtifactHash"}} {
		if artifact.path == "" {
			continue
		}
		hash, err := providers.ArtifactHash(artifact.path)
		if err != nil {
			return nil, err
		}
		if hash != providers.Parameter(record, artifact.key) {
			return nil, nil
		}
	}
	if requested.TeamID != "" && requested.TeamID != providers.Parameter(record, "teamId") {
		return nil, nil
	}
	if err = a.probeControl(ctx, device, true); err != nil {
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
func (a *Authority) retireIdlePreparation(ctx context.Context, id string, requested *providers.Preparation) error {
	device, err := a.Device(ctx, id)
	if err != nil {
		return err
	}
	if device.PreparationID == "" || device.HoldID != "" || device.ActiveInputID != "" || device.Fenced {
		return nil
	}
	record, err := a.completedPreparationBinding(ctx, device)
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
	_, err = a.closePreparation(ctx, record.WorkspaceID, record.PreparationID, preparationClosure{}, map[string]bool{}, nil)
	return err
}
