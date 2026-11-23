package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	NativeSessionHandoffContract   = "native_session_handoff_v2"
	NativeSessionSuccessorContract = "native_session_successor_v1"
)

// NativeSessionHandoff is an attempt-scoped transport successor. The pending
// intent is created atomically with the replacement session; ReadConfirmedAt
// is filled only when a later native read succeeds on that replacement.
type NativeSessionHandoff struct {
	Contract          string `json:"contract"`
	WorkspaceID       string `json:"workspaceId"`
	DeviceID          string `json:"deviceId"`
	RunID             string `json:"runId"`
	AttemptID         string `json:"attemptId"`
	HoldID            string `json:"holdId"`
	PreparationID     string `json:"preparationId"`
	Epoch             string `json:"epoch"`
	OldSessionID      string `json:"oldSessionId"`
	NewSessionID      string `json:"newSessionId"`
	OldClosureID      string `json:"oldClosureId"`
	OldClosureProof   string `json:"oldClosureProof"`
	OldClosureOwner   string `json:"oldClosureOwner"`
	OldClosureOwnerID string `json:"oldClosureOwnerId"`
	CreatedAt         string `json:"createdAt"`
	ReadConfirmedAt   string `json:"readConfirmedAt"`
}

// NativeSessionSuccessorHead is one current chain per attempt. Every edge has
// its own immutable document, so validation never infers a successor from two
// adjacent session-change events.
type NativeSessionSuccessorHead struct {
	Contract         string   `json:"contract"`
	WorkspaceID      string   `json:"workspaceId"`
	DeviceID         string   `json:"deviceId"`
	RunID            string   `json:"runId"`
	AttemptID        string   `json:"attemptId"`
	HoldID           string   `json:"holdId"`
	PreparationID    string   `json:"preparationId"`
	Epoch            string   `json:"epoch"`
	FromSessionID    string   `json:"fromSessionId"`
	CurrentSessionID string   `json:"currentSessionId"`
	HandoffIDs       []string `json:"handoffIds"`
	UpdatedAt        string   `json:"updatedAt"`
}

func NativeSessionHandoffID(device, oldSession, newSession string) string {
	return fmt.Sprintf("native-session-handoff:%s:%s:%s", device, oldSession, newSession)
}

func NativeSessionSuccessorHeadID(device, attempt string) string {
	return fmt.Sprintf("native-session-successor:%s:%s", device, attempt)
}

func NativeSessionHandoffIntentID(device, attempt string) string {
	return fmt.Sprintf("native-session-handoff-intent:%s:%s", device, attempt)
}

func (s *Store) NativeSessionHandoff(ctx context.Context, workspace string, handoff NativeSessionHandoff) (NativeSessionHandoff, error) {
	id := NativeSessionHandoffID(handoff.DeviceID, handoff.OldSessionID, handoff.NewSessionID)
	var current NativeSessionHandoff
	if _, err := s.GetInWorkspace(ctx, "native_session_handoff", id, workspace, &current); err != nil {
		return current, err
	}
	if current != handoff || !validNativeSessionHandoff(current) {
		return NativeSessionHandoff{}, ErrConflict
	}
	return current, nil
}

func (s *Store) NativeSessionHandoffIntent(ctx context.Context, workspace, device, attempt string) (NativeSessionHandoff, int64, error) {
	var intent NativeSessionHandoff
	revision, err := s.GetInWorkspace(ctx, "native_session_handoff_intent", NativeSessionHandoffIntentID(device, attempt), workspace, &intent)
	if err != nil {
		return intent, 0, err
	}
	if intent.DeviceID != device || intent.AttemptID != attempt || !validNativeSessionHandoffIntent(intent) {
		return NativeSessionHandoff{}, 0, ErrConflict
	}
	return intent, revision, nil
}

func (s *Store) NativeSessionSuccessorHead(ctx context.Context, workspace, device, attempt string) (NativeSessionSuccessorHead, error) {
	var head NativeSessionSuccessorHead
	_, err := s.GetInWorkspace(ctx, "native_session_successor", NativeSessionSuccessorHeadID(device, attempt), workspace, &head)
	if err != nil {
		return head, err
	}
	if head.DeviceID != device || head.AttemptID != attempt || !validNativeSessionSuccessorHead(head) {
		return NativeSessionSuccessorHead{}, ErrConflict
	}
	return head, nil
}

func validNativeSessionHandoffIntent(h NativeSessionHandoff) bool {
	if h.Contract != NativeSessionHandoffContract || h.WorkspaceID == "" || h.DeviceID == "" ||
		h.RunID == "" || h.AttemptID == "" || h.HoldID == "" || h.PreparationID == "" ||
		h.Epoch == "" || h.OldSessionID == "" || h.NewSessionID == "" || h.OldSessionID == h.NewSessionID ||
		h.OldClosureID == "" || h.OldClosureProof == "" ||
		h.OldClosureOwner != "run" || h.OldClosureOwnerID != h.RunID || h.CreatedAt == "" ||
		h.ReadConfirmedAt != "" {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, h.CreatedAt)
	return err == nil
}

func validNativeSessionHandoff(h NativeSessionHandoff) bool {
	if !validNativeSessionHandoffIntent(NativeSessionHandoff{
		Contract: h.Contract, WorkspaceID: h.WorkspaceID, DeviceID: h.DeviceID, RunID: h.RunID,
		AttemptID: h.AttemptID, HoldID: h.HoldID, PreparationID: h.PreparationID, Epoch: h.Epoch,
		OldSessionID: h.OldSessionID, NewSessionID: h.NewSessionID, OldClosureID: h.OldClosureID,
		OldClosureProof: h.OldClosureProof, OldClosureOwner: h.OldClosureOwner,
		OldClosureOwnerID: h.OldClosureOwnerID, CreatedAt: h.CreatedAt,
	}) || h.ReadConfirmedAt == "" {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, h.ReadConfirmedAt)
	return err == nil
}

func validNativeSessionSuccessorHead(h NativeSessionSuccessorHead) bool {
	if h.Contract != NativeSessionSuccessorContract || h.WorkspaceID == "" || h.DeviceID == "" ||
		h.RunID == "" || h.AttemptID == "" || h.HoldID == "" || h.PreparationID == "" || h.Epoch == "" ||
		h.FromSessionID == "" || h.CurrentSessionID == "" || len(h.HandoffIDs) == 0 ||
		h.UpdatedAt == "" {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, h.UpdatedAt)
	return err == nil
}

// NativeSessionSuccessor validates the complete edge chain from the attempt's
// immutable SessionIDAtStart to the current session.
func (s *Store) NativeSessionSuccessor(ctx context.Context, workspace, device, attemptID, from, current string) (NativeSessionSuccessorHead, error) {
	if workspace == "" || device == "" || attemptID == "" || from == "" || current == "" {
		return NativeSessionSuccessorHead{}, errors.New("NATIVE_SESSION_SUCCESSOR_SCOPE_REQUIRED")
	}
	head, err := s.NativeSessionSuccessorHead(ctx, workspace, device, attemptID)
	if err != nil {
		return head, err
	}
	if head.FromSessionID != from || head.CurrentSessionID != current {
		return NativeSessionSuccessorHead{}, ErrConflict
	}
	next := from
	for _, id := range head.HandoffIDs {
		var edge NativeSessionHandoff
		if _, err = s.GetInWorkspace(ctx, "native_session_handoff", id, workspace, &edge); err != nil {
			return NativeSessionSuccessorHead{}, err
		}
		if !validNativeSessionHandoff(edge) || edge.WorkspaceID != head.WorkspaceID ||
			edge.DeviceID != head.DeviceID || edge.RunID != head.RunID ||
			edge.AttemptID != head.AttemptID || edge.HoldID != head.HoldID ||
			edge.PreparationID != head.PreparationID || edge.Epoch != head.Epoch ||
			edge.OldSessionID != next {
			return NativeSessionSuccessorHead{}, ErrConflict
		}
		var closure struct {
			ResourceID string `json:"resourceId"`
			Kind       string `json:"kind"`
			DeviceID   string `json:"deviceId"`
			OwnerScope string `json:"ownerScope"`
			OwnerID    string `json:"ownerId"`
			Status     string `json:"status"`
			ProofRef   string `json:"proofRef"`
		}
		if _, err = s.GetInWorkspace(ctx, "closure", edge.OldClosureID, workspace, &closure); err != nil {
			return NativeSessionSuccessorHead{}, err
		}
		if closure.ResourceID != edge.OldClosureID || closure.Kind != "native_session" ||
			closure.DeviceID != head.DeviceID || closure.OwnerScope != "run" ||
			closure.OwnerID != head.RunID || closure.Status != "closed" ||
			closure.ProofRef != edge.OldClosureProof {
			return NativeSessionSuccessorHead{}, ErrConflict
		}
		next = edge.NewSessionID
	}
	if next != current {
		return NativeSessionSuccessorHead{}, ErrConflict
	}
	return head, nil
}
