package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"sort"
	"time"
)

// A captured snapshot describes one instant. Only a retired binding can be
// sealed: its handler and capture producers have finished before the flow set
// is frozen. Neither state claims device proxy/CA trust or complete raw bytes.
type Snapshot struct {
	SnapshotID  string           `json:"snapshotId"`
	WorkspaceID string           `json:"workspaceId"`
	SessionID   string           `json:"sessionId"`
	DeviceID    string           `json:"deviceId"`
	BindingID   string           `json:"bindingId"`
	Generation  string           `json:"generation"`
	Reason      string           `json:"reason"`
	State       string           `json:"state"`
	Flows       []contracts.Flow `json:"flows"`
	CreatedAt   string           `json:"createdAt"`
	ExpiresAt   string           `json:"expiresAt"`
	InFlight    int64            `json:"inFlight"`
	BorrowedBy  string           `json:"borrowedBy,omitempty"`
}

func (n *Netplane) snapshotPolicy(ctx context.Context, workspace string) (*privacy.Context, int64, int, error) {
	var w contracts.Workspace
	revision, err := n.DB.Get(ctx, "workspace", workspace, &w)
	if err != nil {
		return nil, 0, 0, err
	}
	pc, err := n.Privacy.ForWorkspace(w)
	days := 90
	if value, ok := w.Privacy["redactedRetentionDays"].(float64); ok {
		days = int(value)
	}
	return pc, revision, days, err
}

func redactSnapshotFlows(pc *privacy.Context, flows []contracts.Flow) ([]contracts.Flow, error) {
	raw, err := json.Marshal(pc.RedactValue(flows))
	if err != nil {
		return nil, err
	}
	result := []contracts.Flow{}
	err = json.Unmarshal(raw, &result)
	return result, err
}

func (n *Netplane) snapshotFor(ctx context.Context, s Session, reason, state, run string, pc *privacy.Context, days int) (Snapshot, error) {
	flows, err := n.storedFlows(ctx, s.WorkspaceID, s.BindingID)
	if err != nil {
		return Snapshot{}, err
	}
	flows, err = redactSnapshotFlows(pc, flows)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{SnapshotID: store.ID("snapshot"), WorkspaceID: s.WorkspaceID, SessionID: s.SessionID, DeviceID: s.DeviceID, BindingID: s.BindingID, Generation: s.Generation, Reason: reason, State: state, Flows: flows, CreatedAt: store.Now(), ExpiresAt: time.Now().Add(time.Duration(days) * 24 * time.Hour).UTC().Format(time.RFC3339Nano), BorrowedBy: run}, nil
}

func (n *Netplane) CaptureSnapshot(ctx context.Context, workspace, session string) (Snapshot, error) {
	pc, wsRevision, days, err := n.snapshotPolicy(ctx, workspace)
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
	snapshot, err := n.snapshotFor(ctx, s, "manual", "captured", "", pc, days)
	if err != nil {
		return snapshot, err
	}
	if l := n.listeners[s.DeviceID]; l != nil && l.current != nil && l.current.Info.BindingID == s.BindingID {
		snapshot.InFlight = l.current.Active.Load()
	}
	err = n.DB.Batch(ctx, []store.Doc{{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &wsRevision, ReadOnly: true}, {Kind: "network_session", ID: session, Workspace: workspace, Expected: &revision, ReadOnly: true}, {Kind: "manual_network_snapshot", ID: snapshot.SnapshotID, Workspace: workspace, Value: snapshot, CreateOnly: true}}, "network.snapshot_created", snapshot.SnapshotID, nil)
	return snapshot, err
}

func (n *Netplane) Snapshots(ctx context.Context, workspace, session string) ([]Snapshot, error) {
	pc, _, _, err := n.snapshotPolicy(ctx, workspace)
	if err != nil {
		return nil, err
	}
	rows, err := n.DB.List(ctx, "manual_network_snapshot", workspace)
	if err != nil {
		return nil, err
	}
	result := []Snapshot{}
	for _, raw := range rows {
		var snapshot Snapshot
		if err = json.Unmarshal(raw, &snapshot); err != nil {
			return nil, err
		}
		if snapshot.WorkspaceID != workspace {
			return nil, errors.New("FORBIDDEN")
		}
		if session != "" && snapshot.SessionID != session {
			continue
		}
		snapshot.Flows, err = redactSnapshotFlows(pc, snapshot.Flows)
		if err != nil {
			return nil, err
		}
		result = append(result, snapshot)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].CreatedAt > result[j].CreatedAt })
	return result, nil
}

func (n *Netplane) finishBorrowSnapshot(ctx context.Context, snapshot Snapshot, closureErr error) error {
	pc, wsRevision, _, err := n.snapshotPolicy(ctx, snapshot.WorkspaceID)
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
	flows, err := n.storedFlows(ctx, snapshot.WorkspaceID, snapshot.BindingID)
	if err != nil {
		return err
	}
	snapshot.Flows, err = redactSnapshotFlows(pc, flows)
	if err != nil {
		return err
	}
	snapshot.State = "unresolved"
	if closureErr == nil {
		snapshot.State = "sealed"
		snapshot.InFlight = 0
	}
	return n.DB.Batch(ctx, []store.Doc{{Kind: "workspace", ID: snapshot.WorkspaceID, Workspace: snapshot.WorkspaceID, Expected: &wsRevision, ReadOnly: true}, {Kind: "manual_network_snapshot", ID: snapshot.SnapshotID, Workspace: snapshot.WorkspaceID, Value: snapshot, Expected: &revision}}, "network.snapshot_finished", snapshot.SnapshotID, map[string]any{"state": snapshot.State})
}
