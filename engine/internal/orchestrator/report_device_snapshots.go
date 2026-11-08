package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
	"errors"
	"sort"
)

type runDeviceSnapshot struct {
	RunID       string                         `json:"runId"`
	WorkspaceID string                         `json:"workspaceId"`
	Snapshot    contracts.ReportDeviceSnapshot `json:"snapshot"`
}

func deviceSnapshotID(run, phase, target string) string {
	return digest.Hash([]byte(run + "\x00" + phase + "\x00" + target))
}

func selectionDeviceSnapshotDocument(r contracts.Run, d contracts.Device) store.Doc {
	value := runDeviceSnapshot{RunID: r.RunID, WorkspaceID: r.WorkspaceID, Snapshot: contracts.ReportDeviceSnapshot{Device: d, Phase: "selection", CapturedAt: store.Now()}}
	return store.Doc{Kind: "run_device_snapshot", ID: deviceSnapshotID(r.RunID, "selection", d.DeviceID), Workspace: r.WorkspaceID, Value: value, CreateOnly: true}
}

// CapturedAt records when Engine froze the already acquired Device facts. The
// Device's own observation timestamps remain intact; this performs no OS probe.
func (o *Orchestrator) recordAttemptDeviceSnapshot(ctx context.Context, r contracts.Run, a contracts.Attempt, d contracts.Device) error {
	if a.RunID != r.RunID || !contains(r.DeviceIDs, d.DeviceID) || a.DeviceID != d.DeviceID || a.HoldID != d.HoldID || a.EpochAtStart != d.Epoch || a.SessionIDAtStart != d.SessionID {
		return errors.New("ATTEMPT_DEVICE_SNAPSHOT_IDENTITY_MISMATCH")
	}
	var current contracts.Attempt
	revision, err := o.Store.GetInWorkspace(ctx, "attempt", a.AttemptID, r.WorkspaceID, &current)
	if err != nil {
		return err
	}
	if current.RunID != r.RunID || current.AttemptID != a.AttemptID || current.DeviceID != a.DeviceID || current.Lifecycle != "running" || current.SealedAt != "" {
		return errors.New("ATTEMPT_DEVICE_SNAPSHOT_IDENTITY_MISMATCH")
	}
	value := runDeviceSnapshot{RunID: r.RunID, WorkspaceID: r.WorkspaceID, Snapshot: contracts.ReportDeviceSnapshot{Device: d, Phase: "attempt_start", CapturedAt: store.Now(), AttemptID: a.AttemptID}}
	return o.Store.Batch(ctx, []store.Doc{
		{Kind: "attempt", ID: a.AttemptID, Workspace: r.WorkspaceID, Value: a, Expected: &revision},
		{Kind: "run_device_snapshot", ID: deviceSnapshotID(r.RunID, "attempt_start", a.AttemptID), Workspace: r.WorkspaceID, Value: value, CreateOnly: true},
	}, "attempt.device_snapshot", a.AttemptID, nil)
}

func (o *Orchestrator) reportDeviceSnapshots(ctx context.Context, r contracts.Run, attempts []contracts.Attempt) ([]contracts.Device, []contracts.ReportDeviceSnapshot, error) {
	devices := []contracts.Device{}
	snapshots := []contracts.ReportDeviceSnapshot{}
	read := func(phase, target, device, attempt string) (contracts.ReportDeviceSnapshot, error) {
		var value runDeviceSnapshot
		_, err := o.Store.GetInWorkspace(ctx, "run_device_snapshot", deviceSnapshotID(r.RunID, phase, target), r.WorkspaceID, &value)
		if err != nil {
			return contracts.ReportDeviceSnapshot{}, err
		}
		s := value.Snapshot
		if value.WorkspaceID != r.WorkspaceID || value.RunID != r.RunID || s.Phase != phase || s.Device.DeviceID != device || s.AttemptID != attempt || s.CapturedAt == "" {
			return contracts.ReportDeviceSnapshot{}, errors.New("REPORT_DEVICE_SNAPSHOT_IDENTITY_MISMATCH")
		}
		return s, nil
	}
	for _, id := range r.DeviceIDs {
		s, err := read("selection", id, id, "")
		if err != nil {
			return nil, nil, err
		}
		devices = append(devices, s.Device)
		snapshots = append(snapshots, s)
	}
	for _, a := range attempts {
		if a.RunID != r.RunID || !contains(r.DeviceIDs, a.DeviceID) {
			return nil, nil, errors.New("REPORT_DEVICE_SNAPSHOT_IDENTITY_MISMATCH")
		}
		s, err := read("attempt_start", a.AttemptID, a.DeviceID, a.AttemptID)
		if errors.Is(err, store.ErrNotFound) {
			// Admission/definition/cancellation failures can precede the first
			// execution facts. Absence is retained, never filled from current state.
			if len(a.Inputs) == 0 && (a.Lifecycle == "prepare_failed" || a.Lifecycle == "cancelled" || a.Lifecycle == "definition_mismatch" || a.Lifecycle == "host_interrupted") {
				continue
			}
			return nil, nil, errors.New("REPORT_ATTEMPT_DEVICE_SNAPSHOT_REQUIRED")
		}
		if err != nil {
			return nil, nil, err
		}
		if s.Device.Epoch != a.EpochAtStart || s.Device.SessionID != a.SessionIDAtStart || s.Device.HoldID != a.HoldID {
			return nil, nil, errors.New("REPORT_DEVICE_SNAPSHOT_IDENTITY_MISMATCH")
		}
		snapshots = append(snapshots, s)
	}
	sort.Slice(snapshots, func(i, j int) bool {
		a, b := snapshots[i], snapshots[j]
		if a.Phase != b.Phase {
			return a.Phase == "selection"
		}
		if a.Device.DeviceID != b.Device.DeviceID {
			return a.Device.DeviceID < b.Device.DeviceID
		}
		return a.AttemptID < b.AttemptID
	})
	return devices, snapshots, nil
}
