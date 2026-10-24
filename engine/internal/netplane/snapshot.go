package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"time"
)

// A captured snapshot describes one instant. Only a retired binding can be
// sealed: its handler and capture producers have finished before the flow set
// is frozen. Neither state claims device proxy/CA trust or complete raw bytes.
type Snapshot struct {
	SnapshotID   string                         `json:"snapshotId"`
	WorkspaceID  string                         `json:"workspaceId"`
	SessionID    string                         `json:"sessionId"`
	DeviceID     string                         `json:"deviceId,omitempty"`
	BindingID    string                         `json:"bindingId"`
	Generation   string                         `json:"generation"`
	Reason       string                         `json:"reason"`
	State        string                         `json:"state"`
	Flows        []contracts.Flow               `json:"flows"`
	CreatedAt    string                         `json:"createdAt"`
	ExpiresAt    string                         `json:"expiresAt"`
	InFlight     int64                          `json:"inFlight"`
	BorrowedBy   string                         `json:"borrowedBy,omitempty"`
	RuleRevision string                         `json:"ruleRevision,omitempty"`
	MockState    *contracts.NetworkMockSnapshot `json:"mockState,omitempty"`
}

func (n *Netplane) snapshotPolicy(ctx context.Context, workspace string) (int64, int, error) {
	var w contracts.Workspace
	revision, err := n.DB.Get(ctx, "workspace", workspace, &w)
	if err != nil {
		return 0, 0, err
	}
	days := 90
	if declared, ok := w.Evidence["retentionDays"]; ok {
		value, valid := contracts.JSONInteger(declared)
		if !valid || value < 1 || value > 3650 {
			return 0, 0, errors.New("INVALID_SNAPSHOT_RETENTION_DAYS")
		}
		days = int(value)
	}
	return revision, days, err
}

func (n *Netplane) snapshotFor(ctx context.Context, s Session, reason, state, run string, days int) (Snapshot, error) {
	flows, stateSnapshot, binding, err := n.freezeSnapshotFlows(ctx, s.WorkspaceID, s.BindingID)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{SnapshotID: store.ID("snapshot"), WorkspaceID: s.WorkspaceID, SessionID: s.SessionID, DeviceID: s.DeviceID, BindingID: s.BindingID, Generation: binding.Revision, Reason: reason, State: state, Flows: flows, CreatedAt: store.Now(), ExpiresAt: time.Now().Add(time.Duration(days) * 24 * time.Hour).UTC().Format(time.RFC3339Nano), BorrowedBy: run, RuleRevision: binding.RuleRevision, MockState: stateSnapshot}, nil
}

func (n *Netplane) CaptureSnapshot(ctx context.Context, workspace, session string) (Snapshot, error) {
	wsRevision, days, err := n.snapshotPolicy(ctx, workspace)
	if err != nil {
		return Snapshot{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	var s Session
	revision, err := n.DB.Get(ctx, "network_session", session, &s)
	if err != nil {
		return Snapshot{}, err
	}
	if s.WorkspaceID != workspace {
		return Snapshot{}, errors.New("FORBIDDEN")
	}
	snapshot, err := n.snapshotFor(ctx, s, "manual", "captured", "", days)
	if err != nil {
		return snapshot, err
	}
	if l := n.listeners[s.SessionID]; l != nil && l.current != nil && l.current.Info.BindingID == s.BindingID {
		snapshot.InFlight = l.current.Active.Load()
	}
	err = n.DB.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &wsRevision, ReadOnly: true}, {Kind: "network_session", ID: session, Workspace: workspace, Expected: &revision, ReadOnly: true}, {Kind: "manual_network_snapshot", ID: snapshot.SnapshotID, Workspace: workspace, Value: snapshot, CreateOnly: true}}, "network.snapshot_created", snapshot.SnapshotID, nil)
	return snapshot, err
}

func (n *Netplane) finishBorrowSnapshot(ctx context.Context, snapshot Snapshot, closureErr error) error {
	wsRevision, _, err := n.snapshotPolicy(ctx, snapshot.WorkspaceID)
	if err != nil {
		return err
	}
	var stored Snapshot
	revision, err := n.DB.Get(ctx, "manual_network_snapshot", snapshot.SnapshotID, &stored)
	if err != nil {
		return err
	}
	if stored.State != "sealing" || stored.BindingID != snapshot.BindingID || stored.WorkspaceID != snapshot.WorkspaceID {
		return errors.New("NETWORK_SNAPSHOT_STATE_CHANGED")
	}
	flows, stateSnapshot, _, err := n.freezeSnapshotFlows(ctx, snapshot.WorkspaceID, snapshot.BindingID)
	if err != nil {
		return err
	}
	snapshot.Flows = flows
	snapshot.MockState = stateSnapshot
	snapshot.State = "unresolved"
	if closureErr == nil {
		snapshot.State = "sealed"
		snapshot.InFlight = 0
	}
	return n.DB.Batch(ctx, []store.Doc{{Kind: "workspace", ID: snapshot.WorkspaceID, Workspace: snapshot.WorkspaceID, Expected: &wsRevision, ReadOnly: true}, {Kind: "manual_network_snapshot", ID: snapshot.SnapshotID, Workspace: snapshot.WorkspaceID, Value: snapshot, Expected: &revision}}, "network.snapshot_finished", snapshot.SnapshotID, map[string]any{"state": snapshot.State})
}
