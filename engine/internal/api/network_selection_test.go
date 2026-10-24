package api

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/store"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestExplicitNetworkSelectionPreservesBorrowPolicyAndRejectsOldBoolean(t *testing.T) {
	s, _ := testAPI(t)
	ctx := context.Background()
	workspace := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}}
	if err := s.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	selection := map[string]string{"phone": "selected-session"}
	for _, method := range []string{"run.start", "case.tryDraft", "verification.submit", "explore.start"} {
		params := map[string]any{"networkSessions": selection}
		switch method {
		case "run.start":
			params["definitionHash"] = "definition"
			params["deviceIds"] = []string{"phone"}
		case "case.tryDraft":
			params["caseId"] = "case"
			params["expectedRevision"] = 1
			params["deviceIds"] = []string{"phone"}
		case "verification.submit":
			params["goal"] = "requirement"
			params["deviceIds"] = []string{"phone"}
		case "explore.start":
			params["goal"] = "explore"
			params["deviceIds"] = []string{"phone"}
		}
		if err := contracts.Validate("method:"+method, params); err != nil {
			t.Fatal(method, err)
		}
		params["borrowManualNetwork"] = true
		if err := contracts.Validate("method:"+method, params); err == nil {
			t.Fatal("old guessing flag accepted", method)
		}
	}
	req := contracts.APIRequest{WorkspaceID: "w", Params: map[string]any{"networkSessions": selection}}
	p := authz.Principal{Kind: "mcp"}
	if _, err := s.selectedNetworkSessions(ctx, p, req); err == nil || err.Error() != "NETWORK_BORROW_POLICY_DENIED" {
		t.Fatal(err)
	}
	for _, empty := range []map[string]any{{}, {"networkSessions": map[string]string{}}} {
		req.Params = empty
		if selected, err := s.selectedNetworkSessions(ctx, p, req); err != nil || len(selected) != 0 {
			t.Fatal(selected, err)
		}
	}
	req.Params = map[string]any{"networkSessions": selection}
	for _, kind := range []string{"operator", "desktop", "cli"} {
		selected, err := s.selectedNetworkSessions(ctx, authz.Principal{Kind: kind}, req)
		if err != nil || !reflect.DeepEqual(selected, selection) {
			t.Fatal(kind, selected, err)
		}
	}
	workspace.Policy["unattendedBorrowManualNet"] = true
	if err := s.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	selected, err := s.selectedNetworkSessions(ctx, p, req)
	if err != nil || !reflect.DeepEqual(selected, selection) {
		t.Fatal(selected, err)
	}
}

func TestExplorationNetworkSelectionReachesAdmissionAndPreservesBorrowPolicy(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Root: t.TempDir(), Policy: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"deviceIds": []string{"phone"}, "goal": "explore", "networkSessions": map[string]string{"phone": "missing-session"}}
	req := contracts.APIRequest{Method: "explore.start", WorkspaceID: "w", Params: params}
	if _, err := s.testOperation(ctx, authz.Principal{Kind: "mcp"}, req); err == nil || err.Error() != "NETWORK_BORROW_POLICY_DENIED" {
		t.Fatal("exploration bypassed manual network borrow policy", err)
	}
	n := netplane.New(s.Store, s.Evidence)
	t.Cleanup(func() { n.Close() })
	s.Model = model.New(s.Store, s.Evidence)
	s.Orchestrator = orchestrator.New(s.Store, nil, s.Auth, s.Evidence, n, nil)
	status, response := request(t, s, token, "explore.start", "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("request")), params)
	if status != 200 || response.Error.Code != "NETWORK_SESSION_SELECTION_INVALID" {
		t.Fatal("public exploration dropped the selected session before admission", status, response.Error)
	}
	for _, kind := range []string{"run", "exploration_definition"} {
		rows, err := s.Store.List(ctx, kind, "w")
		if err != nil || len(rows) != 0 {
			t.Fatal("invalid selection reached exploration freeze", kind, len(rows), err)
		}
	}
}
