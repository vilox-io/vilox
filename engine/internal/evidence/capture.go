package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
)

// Capture contains the platform capture already validated by the device owner.
// Its screenshot bytes are persisted without decoding or re-encoding.
type Capture struct {
	Tree       []contracts.UINode
	Screenshot []byte
	Platform   string
	AppContext string
	CaptureSeq string
}

type captureProof struct {
	EvidenceID   string  `json:"evidenceId"`
	WorkspaceID  string  `json:"workspaceId"`
	Hash         string  `json:"hash"`
	Kind         string  `json:"kind"`
	Platform     string  `json:"platform"`
	AppContext   string  `json:"appContext"`
	CaptureSeq   string  `json:"captureSeq"`
	DerivedFrom  string  `json:"derivedFrom,omitempty"`
	SourceHash   string  `json:"sourceHash,omitempty"`
	SourceBounds []int64 `json:"sourceBounds,omitempty"`
	Width        int     `json:"width,omitempty"`
	Height       int     `json:"height,omitempty"`
}

func (s *Store) workspaceRevision(ctx context.Context, workspace string) (int64, error) {
	var value contracts.Workspace
	revision, err := s.DB.GetInWorkspace(ctx, "workspace", workspace, workspace, &value)
	if err != nil {
		return 0, err
	}
	if workspace == "" || value.WorkspaceID != workspace {
		return 0, errors.New("WORKSPACE_IDENTITY_INVALID")
	}
	return revision, nil
}

func (s *Store) PutCaptured(ctx context.Context, workspace, kind string, capture *Capture) (contracts.EvidenceItem, error) {
	item, _, err := s.putCaptured(ctx, workspace, kind, capture, false)
	return item, err
}
func (s *Store) PutCapturedPinned(ctx context.Context, workspace, kind string, capture *Capture) (contracts.EvidenceItem, func(), error) {
	return s.putCaptured(ctx, workspace, kind, capture, true)
}
func (s *Store) putCaptured(ctx context.Context, workspace, kind string, capture *Capture, pinned bool) (contracts.EvidenceItem, func(), error) {
	if capture == nil || capture.Platform == "" || capture.AppContext == "" || capture.CaptureSeq == "" {
		return contracts.EvidenceItem{}, nil, errors.New("CAPTURE_IDENTITY_REQUIRED")
	}
	var body []byte
	var err error
	switch kind {
	case "tree":
		body, err = json.Marshal(capture.Tree)
	case "screenshot":
		body = capture.Screenshot
	default:
		return contracts.EvidenceItem{}, nil, errors.New("CAPTURE_KIND_UNSUPPORTED")
	}
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	metadata := *capture
	return s.putOwned(ctx, workspace, kind, body, &metadata, pinned)
}

// PutFlow freezes the complete existing host-owned Flow in its exact workspace.
func (s *Store) PutFlow(ctx context.Context, workspace, flowID string) (contracts.EvidenceItem, error) {
	item, _, err := s.putFlow(ctx, workspace, flowID, false)
	return item, err
}
func (s *Store) PutFlowPinned(ctx context.Context, workspace, flowID string) (contracts.EvidenceItem, func(), error) {
	return s.putFlow(ctx, workspace, flowID, true)
}
func (s *Store) putFlow(ctx context.Context, workspace, flowID string, pinned bool) (contracts.EvidenceItem, func(), error) {
	var raw []byte
	if err := s.DB.DB.QueryRowContext(ctx, "SELECT body FROM docs WHERE kind='flow' AND id=? AND workspace=?", flowID, workspace).Scan(&raw); err != nil {
		return contracts.EvidenceItem{}, nil, errors.New("FLOW_SCOPE_REQUIRED")
	}
	var flow contracts.Flow
	if json.Unmarshal(raw, &flow) != nil || flow.FlowID != flowID || contracts.Validate("Flow", flow) != nil {
		return contracts.EvidenceItem{}, nil, errors.New("FLOW_IDENTITY_INVALID")
	}
	return s.putOwned(ctx, workspace, "network_flow", raw, nil, pinned)
}

func (s *Store) captureProof(ctx context.Context, item contracts.EvidenceItem) (captureProof, error) {
	var proof captureProof
	if _, err := s.DB.GetInWorkspace(ctx, "evidence_capture", item.EvidenceID, item.WorkspaceID, &proof); err != nil {
		return proof, errors.New("EVIDENCE_CAPTURE_PROOF_REQUIRED")
	}
	if proof.EvidenceID != item.EvidenceID || proof.WorkspaceID != item.WorkspaceID || proof.Hash != item.Hash || proof.Kind != item.Kind || proof.Platform == "" || proof.AppContext != item.AppContext || proof.CaptureSeq != item.CaptureSeq {
		return proof, errors.New("EVIDENCE_CAPTURE_PROOF_INVALID")
	}
	return proof, nil
}

// ReadModelOwned returns the same original evidence bytes as every other reader.
// Image/tree provenance remains independently verifiable.
func (s *Store) ReadModelOwned(ctx context.Context, id, workspace string) ([]byte, contracts.EvidenceItem, func(), error) {
	body, item, release, err := s.ReadOwned(ctx, id, workspace)
	if err != nil {
		return nil, item, nil, err
	}
	if item.Kind == "screenshot" || item.Kind == "tree" {
		if _, err = s.captureProof(ctx, item); err != nil {
			release()
			return nil, item, nil, err
		}
	}
	return body, item, release, nil
}
