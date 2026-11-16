package store

import (
	"context"
	"encoding/json"
)

// NetworkRecordingBoundaryEvent reads the original commit/release events in
// the caller's knowledge snapshot. BoundarySeq precedes the boundary event.
type NetworkRecordingBoundaryEvent struct {
	Sequence          int64
	Phase             string
	CheckpointID      string
	BoundarySeq       int64
	ProofEvidenceID   string
	ReleaseEvidenceID string
}

func (s *Store) NetworkRecordingBoundaryEvents(ctx context.Context, workspace, recordingID string, knowledgeThrough int64) ([]NetworkRecordingBoundaryEvent, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT seq,kind,body FROM events
 WHERE workspace=? AND subject=? AND kind IN ('network.recording_started','network.recording_stopping','network.recording_checkpoint_released') AND seq<=? ORDER BY seq`, workspace, recordingID, knowledgeThrough)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []NetworkRecordingBoundaryEvent{}
	for rows.Next() {
		var event NetworkRecordingBoundaryEvent
		var kind string
		var raw []byte
		if err := rows.Scan(&event.Sequence, &kind, &raw); err != nil {
			return nil, err
		}
		var body struct {
			CheckpointID      string `json:"checkpointId"`
			Phase             string `json:"phase"`
			BoundarySeq       *int64 `json:"boundarySeq"`
			ProofEvidenceID   string `json:"proofEvidenceId"`
			ReleaseEvidenceID string `json:"releaseEvidenceId"`
		}
		if json.Unmarshal(raw, &body) != nil || body.CheckpointID == "" {
			return nil, ErrConflict
		}
		event.CheckpointID = body.CheckpointID
		if kind == "network.recording_checkpoint_released" {
			if body.Phase != "start" && body.Phase != "stop" || body.ReleaseEvidenceID == "" {
				return nil, ErrConflict
			}
			event.Phase, event.ReleaseEvidenceID = body.Phase, body.ReleaseEvidenceID
		} else {
			event.Phase = "start"
			if kind == "network.recording_stopping" {
				event.Phase = "stop"
			}
			if body.BoundarySeq == nil || *body.BoundarySeq < 0 || *body.BoundarySeq >= event.Sequence || body.ProofEvidenceID == "" {
				return nil, ErrConflict
			}
			event.BoundarySeq, event.ProofEvidenceID = *body.BoundarySeq, body.ProofEvidenceID
		}
		result = append(result, event)
	}
	return result, rows.Err()
}

type NetworkFlowFirstPublication struct {
	FlowID   string
	Sequence int64
}

// NetworkFlowFirstPublications enumerates actual initial publications, without
// filtering by request matcher or requiring an admission to exist beforehand.
func (s *Store) NetworkFlowFirstPublications(ctx context.Context, workspace, bindingID string, through int64) ([]NetworkFlowFirstPublication, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT i.id,MIN(e.seq) FROM network_index i
 JOIN events e ON e.workspace=i.workspace AND e.subject=i.id AND e.kind='flow.updated' AND e.seq<=?
 WHERE i.kind='flow' AND i.workspace=? AND i.binding_id=? GROUP BY i.id ORDER BY MIN(e.seq)`, through, workspace, bindingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []NetworkFlowFirstPublication{}
	for rows.Next() {
		var publication NetworkFlowFirstPublication
		if err := rows.Scan(&publication.FlowID, &publication.Sequence); err != nil {
			return nil, err
		}
		result = append(result, publication)
	}
	return result, rows.Err()
}
