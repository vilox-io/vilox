package appsdk

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/processgroup"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// Recover only observes a former bridge's exact process birth identity. It
// neither signals an unowned process nor alters any App input's settlement.
func (m *Manager) Recover(ctx context.Context) error {
	rows, err := m.db.List(ctx, "app_sdk_session", "")
	if err != nil {
		return err
	}
	var result error
	for _, raw := range rows {
		var s Session
		if err = json.Unmarshal(raw, &s); err != nil {
			return err
		}
		if s.State == "closed" {
			continue
		}
		m.mu.Lock()
		live := m.byID[s.SessionID] != nil
		m.mu.Unlock()
		if live {
			continue
		}
		var c contracts.ResourceClosure
		cr, err := m.db.GetInWorkspace(ctx, "closure", s.SessionID+":app_sdk_session", s.WorkspaceID, &c)
		if err != nil {
			result = errors.Join(result, err)
			continue
		}
		sr, err := m.db.GetInWorkspace(ctx, "app_sdk_session", s.SessionID, s.WorkspaceID, &s)
		if err != nil {
			result = errors.Join(result, err)
			continue
		}
		proof := ""
		if s.ProcessOwner == nil {
			err = errors.New("APP_SDK_BRIDGE_PROCESS_UNCONFIRMED")
		} else {
			proof, err = confirmBridgeRetired(ctx, *s.ProcessOwner)
		}
		if err == nil && s.StreamAttempted {
			err = m.closeRetiredStream(ctx, s.WorkspaceID, s.StreamID)
		}
		if err != nil {
			s.State, c.Status, c.Reason = "unresolved", "unresolved", "SDK bridge or device stream retirement unconfirmed"
			s.ClosedAt, c.ProofRef = "", ""
		} else {
			s.State, s.ClosedAt, c.Status, c.ProofRef, c.Reason = "closed", store.Now(), "closed", "app-sdk-bridge-retired:"+proof, ""
		}
		if saveErr := m.db.Batch(ctx, []store.Doc{{Kind: "app_sdk_session", ID: s.SessionID, Workspace: s.WorkspaceID, Value: s, Expected: &sr}, {Kind: "closure", ID: c.ResourceID, Workspace: s.WorkspaceID, Value: c, Expected: &cr}}, "app_sdk.recovered", s.SessionID, nil); saveErr != nil {
			result = errors.Join(result, saveErr)
		}
	}
	return result
}

func confirmBridgeRetired(ctx context.Context, owner devicestream.HostOwner) (string, error) {
	proof, err := (providers.DeviceStreamOwnerObserver{}).ConfirmRetired(ctx, owner)
	if err != nil {
		return "", err
	}
	boot, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return "", err
	}
	// The leader may have exited while descendants still own its SDK transport.
	// Observe the old group without signalling an unowned process. A different
	// host boot already proves every member of the original group retired.
	if boot == owner.HostBoot {
		gone, err := processgroup.Gone(owner.PID)
		if err != nil {
			return "", err
		}
		if !gone {
			return "", errors.New("APP_SDK_BRIDGE_GROUP_STILL_ALIVE")
		}
	}
	return "bridge-group-retired:" + proof, nil
}
