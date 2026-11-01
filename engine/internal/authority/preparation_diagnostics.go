package authority

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"reflect"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// A failed archive/checkpoint leaves the original material owned and intact.
// The inspector cannot settle inputs, replace a device, or close resources.
func (a *Authority) checkpointPreparationDiagnostics(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, inspector providers.PreparationDiagnosticsInspector) (contracts.PreparationRecord, error) {
	if resource.Kind != "private_material" || resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return r, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	inspection, err := inspector.InspectPreparationDiagnostics(ctx, r, resource)
	if err != nil {
		return r, err
	}
	if !inspection.ProducerClosed || len(inspection.Items) == 0 {
		return r, errors.New("PREPARATION_DIAGNOSTICS_PRODUCER_UNCONFIRMED")
	}
	if a.Evidence == nil {
		return r, errors.New("PREPARATION_DIAGNOSTICS_EVIDENCE_UNAVAILABLE")
	}
	refs := make([]providers.PreparationDiagnosticReference, 0, len(inspection.Items))
	for _, item := range inspection.Items {
		if item.Kind == "" || len(item.Bytes) == 0 {
			return r, errors.New("PREPARATION_DIAGNOSTIC_INVALID")
		}
		published, release, err := a.Evidence.PutPinned(ctx, r.WorkspaceID, item.Kind, item.Bytes)
		if err != nil {
			return r, err
		}
		defer release()
		digest := sha256.Sum256(item.Bytes)
		if published.Hash != hex.EncodeToString(digest[:]) {
			return r, errors.New("PREPARATION_DIAGNOSTIC_HASH_MISMATCH")
		}
		refs = append(refs, providers.PreparationDiagnosticReference{EvidenceID: published.EvidenceID, Kind: item.Kind, SHA256: published.Hash, Metadata: maps.Clone(item.Metadata)})
	}
	lock := a.lane(r.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	var current contracts.PreparationRecord
	revision, err := a.Store.Get(ctx, "preparation", r.PreparationID, &current)
	if err != nil {
		return r, err
	}
	if !reflect.DeepEqual(current, r) {
		return r, errors.New("PREPARATION_DIAGNOSTICS_OWNER_REVISION_CHANGED")
	}
	found := false
	for i, res := range current.Resources {
		if res.ResourceID == resource.ResourceID {
			if !reflect.DeepEqual(res, resource) {
				return r, errors.New("PREPARATION_DIAGNOSTICS_RESOURCE_CHANGED")
			}
			current.Resources[i].Metadata = maps.Clone(res.Metadata)
			if current.Resources[i].Metadata == nil {
				current.Resources[i].Metadata = map[string]any{}
			}
			current.Resources[i].Metadata["diagnosticEvidence"] = refs
			found = true
			break
		}
	}
	if !found {
		return r, errors.New("PREPARATION_DIAGNOSTICS_RESOURCE_MISSING")
	}
	if err = a.commitPreparation(ctx, current, revision, nil, "device.preparation_diagnostics"); err != nil {
		return r, err
	}
	_, err = a.Store.Get(ctx, "preparation", r.PreparationID, &current)
	return current, err
}
