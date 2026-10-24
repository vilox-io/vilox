package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"testing"
)

func TestPreparationInstallationEvidenceCASDoesNotRewriteUnknownStep(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := New(db, nil, nil)
	ctx := context.Background()
	resource := contracts.ResourceClosure{ResourceID: "source", OwnerID: "prep", DeviceID: "device", Kind: "harmony_main_install_source", Status: "unresolved"}
	original := contracts.PreparationRecord{PreparationID: "prep", DeviceID: "device", State: "needs_attention", Resources: []contracts.ResourceClosure{resource}, Steps: []contracts.PreparationStep{{StepID: "install", State: "unknown"}}}
	if err = db.Put(ctx, "preparation", original.PreparationID, "", original); err != nil {
		t.Fatal(err)
	}
	result := providers.PreparationResult{Binding: map[string]any{"original-evidence": map[string][]byte{"phase0.stdout": []byte{0, 255, 1}}}}
	updated, err := a.checkpointPreparationInstallation(ctx, original, resource, result)
	if err != nil || updated.Steps[0].State != "unknown" || updated.Resources[0].Status != "unresolved" {
		t.Fatal(updated, err)
	}
	if _, err = a.checkpointPreparationInstallation(ctx, original, resource, result); err == nil {
		t.Fatal("stale original revision overwrote checkpoint")
	}
	result.Resources = []contracts.ResourceClosure{resource}
	if _, err = a.checkpointPreparationInstallation(ctx, updated, resource, result); err == nil {
		t.Fatal("inspector closed resource")
	}
}
