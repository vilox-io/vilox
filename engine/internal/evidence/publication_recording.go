package evidence

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// PutNetworkRecordingBoundaryPinned commits the original checkpoint proof and
// the boundary selected by Store in one FULL transaction. The caller retains
// its producer hold until the actual receipt, including after cancellation.
// Guards are the same live attempt/run/device prerequisites as other stages;
// they cannot be replaced by an earlier read of the binding.
func (s *Store) PutNetworkRecordingBoundaryPinned(ctx context.Context, workspace string, boundary store.NetworkRecordingBoundary, proof store.NetworkRecordingBoundaryProof, guards []store.Doc) (store.NetworkRecordingBoundaryReceipt, func(), error) {
	var zero store.NetworkRecordingBoundaryReceipt
	revision, err := s.workspaceRevision(ctx, workspace)
	if err != nil {
		return zero, nil, err
	}
	if len(guards) == 0 {
		return zero, nil, errors.New("NETWORK_RECORDING_BOUNDARY_GUARDS_REQUIRED")
	}
	// Read guards consume bounded metadata, not evidence-object write slots.
	// One source needs attempt/run, device/hold, carrier and producer guards.
	if _, err := stageMetadataBudget(guards, nil); err != nil {
		return zero, nil, err
	}
	owned := append([]store.Doc(nil), guards...)
	for i := range owned {
		guard := &owned[i]
		if !guard.ReadOnly || guard.Value != nil || guard.CreateOnly || guard.Delete || guard.Expected == nil && guard.Check == nil && guard.OwnerGuard == nil {
			return zero, nil, errors.New("NETWORK_RECORDING_BOUNDARY_GUARD_INVALID")
		}
		if guard.Expected != nil {
			expected := *guard.Expected
			guard.Expected = &expected
		}
	}
	if _, err := stageMetadataBudget([]store.Doc{{Value: proof}}, nil); err != nil {
		return zero, nil, err
	}
	raw, err := json.Marshal(proof)
	if err != nil {
		return zero, nil, err
	}
	job, err := s.publisher.submit(ctx, s, workspace,
		[]publicationWrite{{StageWrite: StageWrite{Kind: "network_recording_boundary", Body: raw}}}, revision, true,
		func([]contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) { return owned, nil, nil }, nil, &boundary)
	if err != nil {
		return zero, nil, err
	}
	return *job.resultRecordingBoundary, job.release, nil
}

func snapshotRecordingBoundary(boundary *store.NetworkRecordingBoundary) (*store.NetworkRecordingBoundary, int64, error) {
	if boundary == nil {
		return nil, 0, nil
	}
	charged := *boundary
	charged.ProofEvidenceID = "ev_00000000000000000000000000000000"
	// Account for the queued value, the recording serialization and returned
	// receipt, and the proof's independently decoded publication roster in the
	// transaction. Source refs are appended to both recording copies and also
	// decoded from the proof. Bound before marshaling or deep-copy allocation.
	bound, err := stageMetadataBudget([]store.Doc{
		{Value: charged},
		{Value: charged.Recording},
		{Value: charged.Recording},
		{Value: charged.Publications},
		{Value: charged.SourceEvidenceRefs},
		{Value: charged.SourceEvidenceRefs},
		{Value: charged.SourceEvidenceRefs},
	}, nil)
	if err != nil {
		return nil, 0, err
	}
	raw, err := json.Marshal(boundary)
	if err != nil {
		return nil, 0, err
	}
	var owned store.NetworkRecordingBoundary
	if err := contracts.DecodeJSON(raw, &owned); err != nil {
		return nil, 0, err
	}
	return &owned, bound, nil
}
