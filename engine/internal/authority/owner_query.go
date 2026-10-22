package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
)

// OwnerDeviceClosed concerns the old producer, not the historical outcome of
// its inputs. Only the same release predicate used by Release can cover an
// immutable unknown; consumers must not infer this from settlement strings.
func (a *Authority) OwnerDeviceClosed(ctx context.Context, workspace, owner, device string) (bool, error) {
	if workspace == "" || owner == "" || device == "" {
		return false, errors.New("OWNER_DEVICE_REQUIRED")
	}
	var run contracts.Run
	if _, err := a.Store.GetScoped(ctx, "run", owner, workspace, &run); err == nil {
		if run.RunID != owner || run.WorkspaceID != workspace || !containsString(run.DeviceIDs, device) {
			return false, errors.New("OWNER_DEVICE_MISMATCH")
		}
	} else if errors.Is(err, store.ErrNotFound) {
		hold, err := a.Hold(ctx, owner, workspace)
		if err != nil {
			return false, err
		}
		if hold.OwnerID != owner || hold.DeviceID != device {
			return false, errors.New("OWNER_DEVICE_MISMATCH")
		}
	} else {
		return false, err
	}
	holds, err := a.Store.List(ctx, "hold", workspace)
	if err != nil {
		return false, err
	}
	found := false
	for _, raw := range holds {
		var hold contracts.Hold
		if err := contracts.DecodeJSON(raw, &hold); err != nil {
			return false, err
		}
		if hold.OwnerID != owner || hold.DeviceID != device {
			continue
		}
		found = true
		if hold.WorkspaceID != workspace || hold.State != "released" || hold.ReleaseProof == "" {
			return false, nil
		}
		var closure contracts.ResourceClosure
		if _, err := a.Store.GetScoped(ctx, "closure", hold.HoldID, workspace, &closure); err != nil {
			return false, err
		}
		if closure.Kind != "device_hold" || closure.ResourceID != hold.HoldID || closure.OwnerID != owner ||
			closure.DeviceID != device || closure.Status != "closed" || closure.ProofRef != hold.ReleaseProof {
			return false, nil
		}
	}
	if !found {
		return false, nil
	}
	clear, err := a.ClosuresClearDevice(ctx, owner, device)
	if err != nil || !clear {
		return false, err
	}
	rows, err := a.Store.List(ctx, "input", workspace)
	if err != nil {
		return false, err
	}
	for _, raw := range rows {
		var input contracts.NativeInput
		if err := contracts.DecodeJSON(raw, &input); err != nil {
			return false, err
		}
		if input.OwnerID == owner && input.DeviceID == device && !a.releaseResolved(ctx, input) {
			return false, nil
		}
	}
	return true, nil
}
