package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// The protocol owner supplies the same tickets captured with its input prefix.
// Wait only for their initial durable publication, never their responses. The
// producer hold and all live-prefix leases remain owned by the coordinator.
func awaitInputCheckpointPublications(ctx context.Context, input liveInputCheckpointFacts) ([]store.NetworkRequestPublication, error) {
	if input.Status != "acknowledged" || len(input.Admissions) != len(input.tickets) {
		return nil, errors.New("NETWORK_CHECKPOINT_INPUT_PREFIX_UNCONFIRMED")
	}
	publications := make([]store.NetworkRequestPublication, 0, len(input.tickets))
	for i, ticket := range input.tickets {
		result, err := ticket.wait(ctx)
		if err != nil {
			return nil, err
		}
		if result.Admission != input.Admissions[i] || result.Source.Admission == nil || *result.Source.Admission != result.Admission || result.FirstPublicationSeq <= 0 {
			return nil, errors.New("NETWORK_CHECKPOINT_PUBLICATION_ADMISSION_CHANGED")
		}
		publications = append(publications, store.NetworkRequestPublication{Admission: result.Admission, Source: result.Source, FirstPublicationSeq: result.FirstPublicationSeq})
	}
	return publications, nil
}

// Each capture frontend supplies its current recording contract. Host capture
// requires both finite-prefix/release proofs; native VPN and host-route capture
// retain their own request-coverage producers. Proof presence is never used to
// select an older recording format.
func (n *Netplane) requestClosedRecordingCoverage(ctx context.Context, workspace string, recording attemptRecording, knowledge, proofThrough int64, plan *rulePlan) (requestCoverage, error) {
	var binding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", recording.BindingID, workspace, &binding); err != nil {
		return requestCoverage{}, err
	}
	session, err := captureCurrentSession(ctx, n, workspace, binding.SessionID)
	if err != nil {
		return requestCoverage{}, err
	}
	if isHostCapture(session) {
		return n.requestRecordingWindowCoverage(ctx, workspace, recording, knowledge, proofThrough, plan)
	}
	return n.requestCaptureWindowCoverage(ctx, workspace, recording.BindingID, recording.AfterSeq, *recording.ThroughSeq, knowledge, plan)
}

// All input owners must already have acknowledged and their original tickets
// settled before this call. Reacquire the ordinary admission fence only for
// the guarded publication: waiting for tickets with it held would deadlock the
// original forward handlers. IO owners must be released by the coordinator
// after this actual receipt and before it waits for matching responses.
func (n *Netplane) commitAttemptRecordingCheckpoint(ctx context.Context, workspace string, boundary store.NetworkRecordingBoundary, proof store.NetworkRecordingBoundaryProof, sourceGuards []store.Doc) (store.NetworkRecordingBoundaryReceipt, func(), error) {
	var zero store.NetworkRecordingBoundaryReceipt
	if proof.WorkspaceID != workspace || proof.Phase != boundary.Phase || proof.CheckpointID != boundary.CheckpointID || proof.BindingID != boundary.Recording.BindingID || proof.RecordingID != boundary.Recording.RecordingID {
		return zero, nil, errors.New("NETWORK_CHECKPOINT_RECORDING_OWNER_CHANGED")
	}
	binding, guards, err := n.lockAttemptBinding(ctx, workspace, proof.BindingID)
	if err != nil {
		return zero, nil, err
	}
	defer binding.admission.Unlock()
	if proof.AttemptID != binding.Info.AttemptID || proof.SessionID != binding.Info.SessionID {
		return zero, nil, errors.New("NETWORK_CHECKPOINT_RECORDING_OWNER_CHANGED")
	}
	receipt, release, err := n.Evidence.PutNetworkRecordingBoundaryPinned(ctx, workspace, boundary, proof, append(guards, sourceGuards...))
	if err != nil {
		return zero, nil, err
	}
	if binding.recordings == nil {
		binding.recordings = make(map[string]bool)
	}
	binding.recordings[receipt.Recording.RecordingID] = true
	return receipt, release, nil
}
