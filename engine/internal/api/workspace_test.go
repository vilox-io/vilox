package api

import (
	"context"
	"errors"
	"testing"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestWorkspaceAndInputStatusNeedNoTestRuntime(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{Store: db}
	ctx := context.Background()
	p := authz.Principal{ID: "operator", Kind: "operator", Scopes: []string{"view"}, Workspaces: []string{"*"}}
	created, err := s.dispatch(ctx, p, contracts.APIRequest{Method: "workspace.create", Params: map[string]any{"root": t.TempDir(), "name": "Device tools", "apps": map[string]any{"android": "dev.vilox.demo"}}})
	if err != nil {
		t.Fatal(err)
	}
	w := created.(contracts.Workspace)
	updated, err := s.dispatch(ctx, p, contracts.APIRequest{Method: "workspace.update", WorkspaceID: w.WorkspaceID, Params: map[string]any{"name": "Network tools"}})
	if err != nil || updated.(contracts.Workspace).Name != "Network tools" {
		t.Fatal(updated, err)
	}
	if _, err = s.dispatch(ctx, p, contracts.APIRequest{Method: "policy.update", WorkspaceID: w.WorkspaceID, Params: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.dispatch(ctx, p, contracts.APIRequest{Method: "policy.get", WorkspaceID: w.WorkspaceID}); err != nil {
		t.Fatal(err)
	}
	input := contracts.NativeInput{InputID: "known-input"}
	if err = db.Put(ctx, "input", input.InputID, w.WorkspaceID, input); err != nil {
		t.Fatal(err)
	}
	// A malformed unrelated history entry must not break a point lookup.
	if err = db.Put(ctx, "input", "unrelated", w.WorkspaceID, map[string]any{"inputId": []any{}}); err != nil {
		t.Fatal(err)
	}
	request := contracts.APIRequest{Method: "input.status", WorkspaceID: w.WorkspaceID, Params: map[string]any{"inputId": input.InputID}}
	got, err := s.dispatch(ctx, p, request)
	if err != nil || got.(contracts.NativeInput).InputID != input.InputID {
		t.Fatal(got, err)
	}
	request.WorkspaceID = "another-workspace"
	if _, err = s.dispatch(ctx, p, request); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("input escaped its workspace", err)
	}
}
