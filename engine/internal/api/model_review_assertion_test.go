package api

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestModelReviewRPCRejectsCallerEvidenceAndLegacyOracleWithoutModel(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Privacy: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	s.Orchestrator = orchestrator.New(s.Store, nil, s.Auth, nil, nil, nil, s.Privacy)
	attempt := contracts.Attempt{AttemptID: "a", RunID: "r", SealedAt: "immutable", Lifecycle: "completed", Verdict: contracts.Verdict{Headline: "pass"}, Checks: []contracts.CheckResult{{ObligationID: "same", Source: "backend", Status: "pass", EvidenceRefs: []string{"sensitive-raw-root"}}}}
	if err := s.Store.Put(ctx, "run", "r", "w", contracts.Run{RunID: "r", WorkspaceID: "w", Lifecycle: "completed", SealedAt: "immutable"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Put(ctx, "attempt", "a", "w", attempt); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(attempt)
	status, response := request(t, s, token, "model.review", "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("request")), map[string]any{"attemptId": "a", "obligationId": "same", "evidenceRefs": []string{"sensitive-raw-root"}})
	if status != 400 || response.Error.Code == "" {
		t.Fatal("legacy caller-selected evidence accepted", status, response.Error)
	}
	status, response = request(t, s, token, "model.review", "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("request")), map[string]any{"attemptId": "a", "obligationId": "same"})
	if response.Error.Code != "REVIEW_ASSERTION_UNAVAILABLE" {
		t.Fatal("missing immutable oracle did not stop before nil model gateway", status, response.Error)
	}
	var after contracts.Attempt
	if _, err := s.Store.GetInWorkspace(ctx, "attempt", "a", "w", &after); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(after)
	if string(before) != string(encoded) {
		t.Fatal("sealed attempt changed")
	}
	status, response = request(t, s, token, "model.review", "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("request")), map[string]any{"attemptId": "a", "obligationId": "other"})
	if response.Error.Code != "CHECK_NOT_FROZEN" {
		t.Fatal(status, response.Error)
	}
	if err := s.Store.Put(ctx, "workspace", "other", "other", contracts.Workspace{WorkspaceID: "other", Policy: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	status, response = request(t, s, token, "model.review", "other", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("request")), map[string]any{"attemptId": "a", "obligationId": "same"})
	if response.Error.Code == "" || response.Error.Code == "REVIEW_ASSERTION_UNAVAILABLE" {
		t.Fatal("cross-workspace attempt resolved", status, response.Error)
	}
}
