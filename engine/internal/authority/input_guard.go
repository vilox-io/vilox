package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
)

type recordingAdmissionKey struct{}
type recordingAdmission struct {
	workspace, id string
	revision      int64
}

// WithRecordingAdmission binds the recorder's reserved operation to both FULL
// input barriers. Stopping recording changes this exact document revision.
// Callers cannot supply a document kind, write or arbitrary store predicate.
func WithRecordingAdmission(ctx context.Context, workspace, recordingID string, revision int64) context.Context {
	return context.WithValue(ctx, recordingAdmissionKey{}, recordingAdmission{workspace, recordingID, revision})
}

func (a *Authority) recordingInputGuard(ctx context.Context, workspace, device string, guards []store.Doc) (*store.Doc, error) {
	guard, ok := ctx.Value(recordingAdmissionKey{}).(recordingAdmission)
	if !ok {
		return nil, nil
	}
	if guard.workspace != workspace || guard.id == "" || guard.revision < 1 {
		return nil, errors.New("RECORDING_ADMISSION_INVALID")
	}
	var record contracts.RecordingSession
	revision, err := a.Store.GetInWorkspace(ctx, "recording_session", guard.id, workspace, &record)
	if err != nil {
		return nil, err
	}
	var current contracts.Device
	_, err = a.Store.Get(ctx, "device", device, &current)
	if err != nil {
		return nil, err
	}
	// The caller's existing device CAS binds this read to the same FULL input
	// transaction. A new executor cannot consume an old recording reservation.
	deviceGuard := false
	for _, candidate := range guards {
		if candidate.Kind == "device" && candidate.ID == device && candidate.Expected != nil && candidate.ReadOnly {
			deviceGuard = true
		}
	}
	if !deviceGuard || revision != guard.revision || record.State != "recording" || record.DeviceID != device || current.HoldID != record.HoldID || current.Epoch != record.Epoch || current.SessionID != record.SessionID {
		return nil, store.ErrConflict
	}
	return &store.Doc{Kind: "recording_session", ID: guard.id, Workspace: workspace, Expected: &guard.revision, ReadOnly: true}, nil
}
