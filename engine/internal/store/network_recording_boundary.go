package store

import (
	"context"
	"database/sql"
	"reflect"

	"dev.vilox/engine/internal/contracts"
)

// NetworkRecordingDocument is the existing recording and its authored matcher.
// Membership sequences belong to the transaction that publishes the boundary.
type NetworkRecordingDocument struct {
	contracts.NetworkRecording
	WorkspaceID string                        `json:"workspaceId"`
	Match       contracts.NetworkRequestMatch `json:"match"`
}

type NetworkRequestPublication struct {
	Admission           NetworkRequestAdmission `json:"admission"`
	Source              NetworkFlowSource       `json:"source"`
	FirstPublicationSeq int64                   `json:"firstPublicationSeq"`
}

// The source/protocol owners establish exhaustion before submitting this data.
// Store checks the admitted publications and evidence in the same transaction
// as the recording boundary; it never waits for an IO owner under a DB lock.
type NetworkRecordingBoundary struct {
	Phase              string
	CheckpointID       string
	Recording          NetworkRecordingDocument
	Expected           *int64
	ProofEvidenceID    string
	SourceEvidenceRefs []string
	Publications       []NetworkRequestPublication
}

type NetworkRecordingBoundaryReceipt struct {
	Recording    NetworkRecordingDocument
	CheckpointID string
	BoundarySeq  int64
}

func (s *Store) writeNetworkRecordingBoundary(ctx context.Context, tx *sql.Tx, workspace string, boundary NetworkRecordingBoundary) (NetworkRecordingBoundaryReceipt, error) {
	var zero NetworkRecordingBoundaryReceipt
	r := boundary.Recording
	if workspace == "" || r.WorkspaceID != workspace || r.RecordingID == "" || r.BindingID == "" || r.AttemptID == "" ||
		r.State != "recording" || boundary.CheckpointID == "" || boundary.ProofEvidenceID == "" {
		return zero, ErrConflict
	}
	var binding contracts.Binding
	if _, err := mockRead(ctx, tx, "binding", r.BindingID, workspace, &binding); err != nil {
		return zero, err
	}
	if binding.BindingID != r.BindingID || binding.AttemptID != r.AttemptID || binding.State != "active" || !binding.Ready {
		return zero, ErrConflict
	}
	var proof contracts.EvidenceItem
	if _, err := mockRead(ctx, tx, "evidence", boundary.ProofEvidenceID, workspace, &proof); err != nil {
		return zero, err
	}
	if proof.WorkspaceID != workspace || proof.Kind != "network_recording_boundary" || proof.Availability != "available" {
		return zero, ErrConflict
	}
	// The caller's immutable proof is the actual object committed by this stage,
	// not a caller-provided ID associated with another cut or ticket roster.
	var raw []byte
	if err := tx.QueryRowContext(ctx, "SELECT data FROM evidence_objects WHERE hash=?", proof.Hash).Scan(&raw); err != nil {
		return zero, err
	}
	var actual NetworkRecordingBoundaryProof
	if err := contracts.DecodeJSON(raw, &actual); err != nil {
		return zero, ErrConflict
	}
	if actual.Contract != RecordingBoundaryContract || actual.Phase != boundary.Phase || actual.CheckpointID != boundary.CheckpointID ||
		actual.WorkspaceID != workspace || actual.BindingID != r.BindingID || actual.AttemptID != r.AttemptID || actual.SessionID != binding.SessionID ||
		actual.RecordingID != r.RecordingID || len(actual.SourceEvidenceRefs) == 0 || !reflect.DeepEqual(actual.SourceEvidenceRefs, boundary.SourceEvidenceRefs) || !reflect.DeepEqual(actual.Publications, boundary.Publications) {
		return zero, ErrConflict
	}
	sourceRefs := make(map[string]bool, len(actual.SourceEvidenceRefs))
	for _, id := range actual.SourceEvidenceRefs {
		if id == "" || sourceRefs[id] {
			return zero, ErrConflict
		}
		sourceRefs[id] = true
		var item contracts.EvidenceItem
		if _, err := mockRead(ctx, tx, "evidence", id, workspace, &item); err != nil {
			return zero, err
		}
		if item.WorkspaceID != workspace || item.Availability != "available" {
			return zero, ErrConflict
		}
	}
	seen := make(map[string]bool, len(boundary.Publications))
	for _, publication := range boundary.Publications {
		a := publication.Admission
		if a.FlowID == "" || a.DomainID == "" || a.Ordinal == 0 || publication.FirstPublicationSeq <= 0 || seen[a.FlowID] {
			return zero, ErrConflict
		}
		seen[a.FlowID] = true
		var source NetworkFlowSource
		if _, err := mockRead(ctx, tx, "network_flow_source", a.FlowID, workspace, &source); err != nil {
			return zero, err
		}
		if source.BindingID != binding.BindingID || source.SessionID != binding.SessionID || source.AttemptID != binding.AttemptID ||
			source.WorkspaceID != workspace || source.Admission == nil || *source.Admission != a || !reflect.DeepEqual(source, publication.Source) {
			return zero, ErrConflict
		}
		var first sql.NullInt64
		if err := tx.QueryRowContext(ctx, "SELECT MIN(seq) FROM events WHERE workspace=? AND kind='flow.updated' AND subject=?", workspace, a.FlowID).Scan(&first); err != nil {
			return zero, err
		}
		if !first.Valid || first.Int64 != publication.FirstPublicationSeq {
			return zero, ErrConflict
		}
	}
	var sequence int64
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(MAX(seq),0) FROM events").Scan(&sequence); err != nil {
		return zero, err
	}
	doc := Doc{Kind: "network_recording", ID: r.RecordingID, Workspace: workspace}
	switch boundary.Phase {
	case "start":
		if boundary.Expected != nil || r.AfterSeq != 0 || r.ThroughSeq != nil || r.StoppedAt != "" || r.StartedAt == "" || r.Count != 0 || r.ArchiveEvidenceID != "" || r.ArchiveHash != "" || r.Replay != nil {
			return zero, ErrConflict
		}
		r.AfterSeq, doc.CreateOnly = sequence, true
	case "stop":
		if boundary.Expected == nil {
			return zero, ErrConflict
		}
		var original NetworkRecordingDocument
		revision, err := mockRead(ctx, tx, "network_recording", r.RecordingID, workspace, &original)
		if err != nil {
			return zero, err
		}
		if revision != *boundary.Expected || !reflect.DeepEqual(original, r) || r.ThroughSeq != nil || sequence < r.AfterSeq {
			return zero, ErrConflict
		}
		r.ThroughSeq, r.StoppedAt, doc.Expected = &sequence, Now(), boundary.Expected
	default:
		return zero, ErrConflict
	}
	refs := make(map[string]bool, len(r.EvidenceRefs)+len(actual.SourceEvidenceRefs)+1)
	r.EvidenceRefs = append([]string(nil), r.EvidenceRefs...)
	for _, id := range r.EvidenceRefs {
		refs[id] = true
	}
	for _, id := range append([]string{boundary.ProofEvidenceID}, actual.SourceEvidenceRefs...) {
		if !refs[id] {
			r.EvidenceRefs = append(r.EvidenceRefs, id)
			refs[id] = true
		}
	}
	if err := contracts.Validate("NetworkRecording", r.NetworkRecording); err != nil {
		return zero, ErrConflict
	}
	doc.Value = r
	if _, err := s.writeDocuments(ctx, tx, []Doc{doc}); err != nil {
		return zero, err
	}
	event := "network.recording_started"
	if boundary.Phase == "stop" {
		event = "network.recording_stopping"
	}
	if err := writeEvents(ctx, tx, []EventData{{Workspace: workspace, Kind: event, Subject: r.RecordingID,
		Data: map[string]any{"checkpointId": boundary.CheckpointID, "boundarySeq": sequence, "proofEvidenceId": boundary.ProofEvidenceID}}}); err != nil {
		return zero, err
	}
	return NetworkRecordingBoundaryReceipt{Recording: r, CheckpointID: boundary.CheckpointID, BoundarySeq: sequence}, nil
}

const RecordingBoundaryContract = "network_source_publication_prefix_v1"

// SourceEvidenceRefs must contain the verified producer, wire/protocol and
// source-inventory proofs. Each owner establishes its own facts before this
// publication stage; the original request bodies and live knowledge stay live.
type NetworkRecordingBoundaryProof struct {
	Contract           string                      `json:"contract"`
	Phase              string                      `json:"phase"`
	CheckpointID       string                      `json:"checkpointId"`
	WorkspaceID        string                      `json:"workspaceId"`
	RecordingID        string                      `json:"recordingId"`
	BindingID          string                      `json:"bindingId"`
	AttemptID          string                      `json:"attemptId"`
	SessionID          string                      `json:"sessionId"`
	SourceEvidenceRefs []string                    `json:"sourceEvidenceRefs"`
	Publications       []NetworkRequestPublication `json:"publications"`
}
