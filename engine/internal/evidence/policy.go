package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"encoding/json"
	"errors"
)

type policyProof struct {
	EvidenceID   string  `json:"evidenceId"`
	WorkspaceID  string  `json:"workspaceId"`
	Fingerprint  string  `json:"fingerprint"`
	Hash         string  `json:"hash"`
	Kind         string  `json:"kind"`
	Source       string  `json:"source"`
	Platform     string  `json:"platform,omitempty"`
	AppContext   string  `json:"appContext,omitempty"`
	CaptureSeq   string  `json:"captureSeq,omitempty"`
	PageAllowed  bool    `json:"pageAllowed"`
	DerivedFrom  string  `json:"derivedFrom,omitempty"`
	SourceHash   string  `json:"sourceHash,omitempty"`
	SourceBounds []int64 `json:"sourceBounds,omitempty"`
	Width        int     `json:"width,omitempty"`
	Height       int     `json:"height,omitempty"`
}

func (s *Store) preparePrivacy(ctx context.Context, workspace string) (*privacy.Context, int64, error) {
	var w contracts.Workspace
	revision, err := s.DB.Get(ctx, "workspace", workspace, &w)
	if err != nil || w.WorkspaceID != workspace || workspace == "" {
		return nil, 0, errors.New("WORKSPACE_PRIVACY_CONTEXT_UNAVAILABLE")
	}
	pc, err := s.Privacy.ForWorkspace(w)
	return pc, revision, err
}

func (s *Store) PrivacyContext(ctx context.Context, workspace string) (*privacy.Context, error) {
	pc, _, err := s.preparePrivacy(ctx, workspace)
	return pc, err
}

// PutCaptured has no caller-supplied masking/permission boolean or bytes. The
// capture mechanism alone produces those bytes and its policy fingerprint.
func (s *Store) PutCaptured(ctx context.Context, workspace, kind string, capture *privacy.Capture) (contracts.EvidenceItem, error) {
	item, _, err := s.putCaptured(ctx, workspace, kind, capture, false)
	return item, err
}

func (s *Store) PutCapturedPinned(ctx context.Context, workspace, kind string, capture *privacy.Capture) (contracts.EvidenceItem, func(), error) {
	return s.putCaptured(ctx, workspace, kind, capture, true)
}

func (s *Store) putCaptured(ctx context.Context, workspace, kind string, capture *privacy.Capture, pinned bool) (contracts.EvidenceItem, func(), error) {
	pc, rev, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	if capture == nil || capture.Fingerprint() == "" || capture.WorkspaceID() != workspace || capture.Fingerprint() != pc.Fingerprint() {
		return contracts.EvidenceItem{}, nil, errors.New("CAPTURE_PRIVACY_POLICY_CHANGED")
	}
	data, err := capture.Bytes(kind)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	return s.putOwned(ctx, workspace, kind, data, capture.Mask() != "masked", capture.Mask(), pc, rev, capture, false, pinned)
}

// PutFlow freezes an existing host-owned Flow in the exact workspace. It never
// promotes arbitrary caller JSON to a trusted protocol record.
func (s *Store) PutFlow(ctx context.Context, workspace, flowID string) (contracts.EvidenceItem, error) {
	item, _, err := s.putFlow(ctx, workspace, flowID, false)
	return item, err
}

func (s *Store) PutFlowPinned(ctx context.Context, workspace, flowID string) (contracts.EvidenceItem, func(), error) {
	return s.putFlow(ctx, workspace, flowID, true)
}

func (s *Store) putFlow(ctx context.Context, workspace, flowID string, pinned bool) (contracts.EvidenceItem, func(), error) {
	pc, revision, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	var raw []byte
	if err = s.DB.DB.QueryRowContext(ctx, "SELECT body FROM docs WHERE kind='flow' AND id=? AND workspace=?", flowID, workspace).Scan(&raw); err != nil {
		return contracts.EvidenceItem{}, nil, errors.New("FLOW_SCOPE_REQUIRED")
	}
	var flow contracts.Flow
	if json.Unmarshal(raw, &flow) != nil || flow.FlowID != flowID || contracts.Validate("Flow", flow) != nil {
		return contracts.EvidenceItem{}, nil, errors.New("FLOW_IDENTITY_INVALID")
	}
	data, err := json.Marshal(pc.RedactValue(flow))
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	return s.putOwned(ctx, workspace, "network_flow", data, false, "masked", pc, revision, nil, true, pinned)
}

func (s *Store) redactReadData(ctx context.Context, item contracts.EvidenceItem, data []byte, pc *privacy.Context) []byte {
	var proof policyProof
	if _, err := s.DB.Get(ctx, "evidence_policy", item.EvidenceID, &proof); err == nil && proof.WorkspaceID == item.WorkspaceID && proof.Hash == item.Hash && proof.Kind == item.Kind {
		if proof.Source == "protocol" {
			if redacted, err := redactProtocolEvidence(pc, item.Kind, data); err == nil {
				return redacted
			}
		}
		var value any
		if proof.Source == "capture" && item.Kind == "tree" {
			var nodes []contracts.UINode
			if json.Unmarshal(data, &nodes) == nil {
				value = nodes
			}
		}
		if proof.Source == "flow" && item.Kind == "network_flow" {
			var flow contracts.Flow
			if json.Unmarshal(data, &flow) == nil {
				value = flow
			}
		}
		if value != nil {
			if raw, err := json.Marshal(pc.RedactValue(value)); err == nil {
				return raw
			}
		}
	}
	return pc.Redact(data)
}

func (s *Store) checkPolicy(ctx context.Context, item contracts.EvidenceItem, pc *privacy.Context, model bool) error {
	var proof policyProof
	if _, err := s.DB.Get(ctx, "evidence_policy", item.EvidenceID, &proof); err != nil {
		return errors.New("EVIDENCE_PRIVACY_PROOF_REQUIRED")
	}
	if proof.EvidenceID != item.EvidenceID || proof.WorkspaceID != item.WorkspaceID || proof.Fingerprint != pc.Fingerprint() || proof.Hash != item.Hash || proof.Kind != item.Kind || proof.AppContext != item.AppContext || proof.CaptureSeq != item.CaptureSeq {
		return errors.New("EVIDENCE_PRIVACY_POLICY_CHANGED")
	}
	if item.Kind == "screenshot" || item.Kind == "tree" {
		if proof.Source != "capture" {
			return errors.New("EVIDENCE_CAPTURE_PROOF_REQUIRED")
		}
		if model && (!proof.PageAllowed || !pc.ModelAppAllowed(proof.Platform, proof.AppContext)) {
			return errors.New("MODEL_EVIDENCE_POLICY_DENIED")
		}
	} else if model && ((proof.Source != "workspace-text" && proof.Source != "flow") || !pc.ModelTextAllowed()) {
		return errors.New("MODEL_EVIDENCE_POLICY_DENIED")
	}
	return nil
}

// ReadModelOwned checks current policy and a verifiable capture proof, not the old
// ModelAllowed field. Returning text also applies freshly loaded secret values.
func (s *Store) ReadModelOwned(ctx context.Context, id, workspace string, expected *privacy.Context) ([]byte, contracts.EvidenceItem, func(), error) {
	pc, _, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return nil, contracts.EvidenceItem{}, nil, err
	}
	if expected == nil || expected.WorkspaceID() != workspace || expected.Fingerprint() != pc.Fingerprint() {
		return nil, contracts.EvidenceItem{}, nil, errors.New("MODEL_PRIVACY_POLICY_CHANGED")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readOwned(ctx, id, workspace, "model", false, pc, true)
}
