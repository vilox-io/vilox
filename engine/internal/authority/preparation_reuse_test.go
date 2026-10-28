package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/providers"
)

type productIdentityProvider struct {
	*bindingLifecycleProvider
	match bool
	err   error
	calls int
}

func (p *productIdentityProvider) PreparationArtifactsMatch(context.Context, contracts.PreparationRecord, providers.Preparation) (bool, error) {
	p.calls++
	return p.match, p.err
}

func TestPreparationReuseDelegatesCompleteProductIdentityToItsPlatform(t *testing.T) {
	a, p, id := bindingLifecycleFixture(t)
	ctx := context.Background()
	record := completedBindingFixture(t, a, id, "w")
	artifact := filepath.Join(t.TempDir(), "same-descriptor.xctestrun")
	if err := os.WriteFile(artifact, []byte("unchanged descriptor"), 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := providers.ArtifactHash(artifact)
	if err != nil {
		t.Fatal(err)
	}
	record.Parameters = map[string]any{"app": "dev.vilox.fixture", "allowedApps": []string{"dev.vilox.fixture"}, "artifactHash": hash}
	if err = a.Store.Put(ctx, "preparation", record.PreparationID, "w", record); err != nil {
		t.Fatal(err)
	}
	owner := &productIdentityProvider{bindingLifecycleProvider: p}
	a.providers["android"] = owner
	prepared, err := a.currentPreparation(ctx, id, providers.Preparation{WorkspaceID: "w", Artifact: artifact})
	if err != nil || prepared != nil || owner.calls != 1 {
		t.Fatal("descriptor equality bypassed the platform product identity", prepared, owner.calls, err)
	}
	owner.err = errors.New("fixture product graph unreadable")
	if _, err = a.Prepare(ctx, id, providers.Preparation{WorkspaceID: "w", Artifact: artifact}); !errors.Is(err, owner.err) {
		t.Fatal("product preflight error was not retained", err)
	}
	if p.plans.Load() != 0 || p.effects.Load() != 0 || len(p.closed) != 0 {
		t.Fatal("product preflight error changed the healthy source")
	}
}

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
