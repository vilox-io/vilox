package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestAILockHumanReviewFreezesSourceAndReplaysWithoutModel(t *testing.T) {
	o, workspace, producing, provider := liveAgentFixture(t)
	ctx := context.Background()
	var decisions atomic.Int32
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decisions.Add(1)
		writeGoalDecision(t, w, readGoalDecision(t, r), `tap id="login"`)
	}))
	defer modelServer.Close()
	configureAgentModel(t, o, "decide", modelServer.URL)
	proposal, err := o.ResolveAIAction(ctx, workspace.WorkspaceID, producing, contracts.AttemptAgentResolveParams{Description: "Open login", Action: "tap"})
	if err != nil {
		t.Fatal(err)
	}
	if proposal.Revision != 1 || proposal.Platform != "android" || len(proposal.EvidenceRefs) == 0 || decisions.Load() != 1 {
		t.Fatal("resolution lost its current source", proposal, decisions.Load())
	}
	if inputs, err := o.Authority.Inputs(ctx, producing.RunID); err != nil || len(inputs) != 0 {
		t.Fatal("read-only resolution dispatched input", inputs, err)
	}
	if _, err = o.ReviewAILock(ctx, "other", proposal.ProposalID, 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("cross-workspace review accepted", err)
	}
	if _, err = o.ReviewAILock(ctx, workspace.WorkspaceID, proposal.ProposalID, 2); !errors.Is(err, store.ErrConflict) {
		t.Fatal("unreviewed revision accepted", err)
	}
	reviewed, err := o.ReviewAILock(ctx, workspace.WorkspaceID, proposal.ProposalID, 1)
	if err != nil || reviewed.ReviewedAt == "" || reviewed.Revision != 2 {
		t.Fatal(reviewed, err)
	}
	if _, err = o.ReviewAILock(ctx, workspace.WorkspaceID, proposal.ProposalID, 1); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale review repeated", err)
	}
	lockPath := filepath.Join(workspace.Root, "vilox.ai.lock")
	lock, _ := json.Marshal(contracts.AILockFile{SchemaVersion: 1, Entries: []contracts.AILockEntry{reviewed}})
	if err = os.WriteFile(lockPath, lock, 0600); err != nil {
		t.Fatal(err)
	}
	source := `import {test} from '@vilox/test';test('locked login',{requires:{}},async ctx=>{await ctx.app.ai.tap('Open login')});`
	definition := collectGoalTestSource(t, o, workspace.WorkspaceID, source)
	// The config must be collected with the asset. Recollect with the explicit AI
	// path, never infer a file from its name or read current disk during replay.
	definition, err = o.CollectSource(ctx, workspace.WorkspaceID, source, map[string]any{"ai": map[string]any{"lock": "vilox.ai.lock"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(lockPath, []byte(`{"schemaVersion":1,"entries":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	modelServer.Close()
	socketDir, err := os.MkdirTemp("/tmp", "vilox-ai-lock-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socketDir)
	listener, err := net.Listen("unix", filepath.Join(socketDir, "rpc.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var dispatched atomic.Int32
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request contracts.APIRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		params := request.Params
		operation, _ := params["operation"].(string)
		attemptID, _ := params["attemptId"].(string)
		operationParams, _ := params["params"].(map[string]any)
		if operation == "native.action" {
			dispatched.Add(1)
		}
		principal := authz.Principal{Kind: "worker", AttemptID: attemptID, Scopes: []string{"attempt"}, Workspaces: []string{workspace.WorkspaceID}}
		result, err := o.Op(r.Context(), principal, workspace.WorkspaceID, attemptID, operation, operationParams)
		if err != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": err.Error()}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": result})
	})}
	go server.Serve(listener)
	defer server.Close()
	o.Workers.Socket = filepath.Join(socketDir, "rpc.sock")
	var run contracts.Run
	if _, err = o.Store.Get(ctx, "run", producing.RunID, &run); err != nil {
		t.Fatal(err)
	}
	run.DefinitionHash = definition.DefinitionHash
	run.Kind = "draft"
	if err = o.Store.Put(ctx, "run", run.RunID, workspace.WorkspaceID, run); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"locked-first", "locked-second"} {
		attempt := producing
		attempt.AttemptID, attempt.TestID, attempt.DefinitionHash = id, definition.Manifest[0].TestID, definition.DefinitionHash
		if err = o.Store.Put(ctx, "attempt", id, workspace.WorkspaceID, attempt); err != nil {
			t.Fatal(err)
		}
		result, err := o.Workers.ExecuteAttempt(ctx, definition, attempt.TestID, id, attempt.DeviceID, "test-token", 10*time.Second)
		if err != nil || result["status"] != "completed" {
			t.Fatal("locked replay called the unavailable model or read the edited lock", result, err)
		}
	}
	if dispatched.Load() != 2 || decisions.Load() != 1 {
		t.Fatal("replay inferred or duplicated an action", dispatched.Load(), decisions.Load())
	}
	commands := provider.Commands()
	native := 0
	for _, command := range commands {
		if command.Operation == "act" {
			native++
		}
	}
	if native < 2 {
		t.Fatal("author replay did not reach the real Authority Act path", commands)
	}
}

func TestAIResolutionCancellationNeverWritesALockProposalOrDispatchesInput(t *testing.T) {
	o, workspace, attempt, _ := liveAgentFixture(t)
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		readGoalDecision(t, r)
		close(entered)
		<-r.Context().Done()
	}))
	defer server.Close()
	configureAgentModel(t, o, "decide", server.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := o.ResolveAIAction(ctx, workspace.WorkspaceID, attempt, contracts.AttemptAgentResolveParams{Description: "Open login", Action: "tap"})
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("resolution did not reach model")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled resolution did not retire")
	}
	proposals, err := o.Store.List(context.Background(), "ai_selector_proposal", workspace.WorkspaceID)
	if err != nil || len(proposals) != 0 {
		t.Fatal("cancelled model produced a reusable lock", proposals, err)
	}
	inputs, err := o.Authority.Inputs(context.Background(), attempt.RunID)
	if err != nil || len(inputs) != 0 {
		t.Fatal("resolution cancellation sent input", inputs, err)
	}
}
