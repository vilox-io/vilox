package authority

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/providers"
)

func TestPrepareReusesTheHealthySourceWithoutAnotherSetupOrInstall(t *testing.T) {
	a, p, id := bindingLifecycleFixture(t)
	ctx := context.Background()
	record := completedBindingFixture(t, a, id, "w")
	record.Parameters = map[string]any{"app": "dev.vilox.fixture", "allowedApps": []string{"dev.vilox.fixture"}}
	if err := a.Store.Put(ctx, "preparation", record.PreparationID, "w", record); err != nil {
		t.Fatal(err)
	}
	prepared, err := a.Prepare(ctx, id, providers.Preparation{WorkspaceID: "w"})
	if err != nil || prepared.Device.PreparationID != record.PreparationID || prepared.Device.Control.Status != "connected" {
		t.Fatal(prepared, err)
	}
	if p.plans.Load() != 0 || p.effects.Load() != 0 || len(p.closed) != 0 {
		t.Fatal("reuse installed, restarted or closed an existing source")
	}
}

func TestPrepareDoesNotRetireAnIdleSourceUntilRequestedArtifactExists(t *testing.T) {
	a, p, id := bindingLifecycleFixture(t)
	ctx := context.Background()
	record := completedBindingFixture(t, a, id, "w")
	_, err := a.Prepare(ctx, id, providers.Preparation{WorkspaceID: "w", Artifact: "/missing-vilox-candidate.apk"})
	if err == nil || len(p.closed) != 0 {
		t.Fatal("missing candidate stopped the existing source", err, p.closed)
	}
	current := capturedDevice(t, a, ctx, id)
	if current.PreparationID != record.PreparationID {
		t.Fatal("preflight changed the owner", current)
	}
}

func TestPrepareDoesNotReplaceAnUnresolvedSource(t *testing.T) {
	a, p, id := bindingLifecycleFixture(t)
	ctx := context.Background()
	record := completedBindingFixture(t, a, id, "w")
	record.BindingProof = nil
	if err := a.Store.Put(ctx, "preparation", record.PreparationID, "w", record); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Prepare(ctx, id, providers.Preparation{WorkspaceID: "w"}); err == nil {
		t.Fatal("unresolved source was treated as a fresh device")
	}
	if p.plans.Load() != 0 || p.effects.Load() != 0 || len(p.closed) != 0 {
		t.Fatal("unresolved source dispatched replacement or cleanup")
	}
}
