package authz

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"slices"
	"testing"
)

func TestProgramCommandCredentialIsScopedNonHumanAndRevocable(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := New(db)
	for _, id := range []string{"one", "two"} {
		if err := db.Put(ctx, "workspace", id, id, contracts.Workspace{WorkspaceID: id, Root: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}
	token, err := a.Client(ctx, "cli", "cli", []string{"view", "run", "control.manual", "policy.admin"})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := a.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := a.DelegateProgram(ctx, parent, "one", nil)
	if err != nil {
		t.Fatal(err)
	}
	child, err := a.Authenticate(ctx, "Bearer "+grant["token"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if child.Kind != "program" || !child.Has("view", "one") || child.Has("view", "two") || child.Has("run", "one") || child.Has("control.manual", "one") || child.Require("view", "one", true) == nil || len(child.Scopes) != 1 {
		t.Fatal("default program command received broader authority", child)
	}
	if _, err := a.DelegateProgram(ctx, child, "one", nil); err == nil {
		t.Fatal("program credential delegated another host credential")
	}
	if err := a.RevokeProgram(ctx, parent, "two", child.ID); err == nil {
		t.Fatal("other workspace revoked credential")
	}
	if err := a.RevokeProgram(ctx, parent, "one", child.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Authenticate(ctx, "Bearer "+grant["token"].(string)); err == nil {
		t.Fatal("exited command retained host authority")
	}
}

func TestProgramDomainsAreExplicitAndDoNotRequireAnAuthorRoot(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := New(db)
	policy := map[string]any{"device": true, "network": true, "run": true}
	w := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{"program": policy}}
	if err := db.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	parent, err := a.Operator(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		domain string
		allow  []string
		deny   []string
	}{
		{"device", []string{"manual.open", "manual.action", "device.app.list", "device.app.install"}, []string{"network.open", "run.start"}},
		{"network", []string{"network.open", "network.apply", "network.close"}, []string{"manual.open", "run.start"}},
		{"run", []string{"case.save", "case.tryDraft", "run.start"}, []string{"manual.open", "network.open"}},
	} {
		t.Run(test.domain, func(t *testing.T) {
			grant, err := a.DelegateProgram(ctx, parent, "w", []string{test.domain})
			if err != nil {
				t.Fatal(err)
			}
			child, err := a.Authenticate(ctx, "Bearer "+grant["token"].(string))
			if err != nil {
				t.Fatal(err)
			}
			for _, method := range append(test.allow, "network.status") {
				if !ProgramAllowed(method, contracts.Methods[method], child.Scopes, policy) {
					t.Fatal("missing operation", method, child.Scopes)
				}
			}
			for _, method := range append(test.deny, "auth.delegateMcp", "auth.delegateProgram", "auth.revokeProgram", "case.freeze", "policy.update", "attempt.op", "engine.stop") {
				if ProgramAllowed(method, contracts.Methods[method], child.Scopes, policy) {
					t.Fatal("unrelated authority", method, child.Scopes)
				}
			}
			if slices.Contains(child.Scopes, "policy.admin") || child.Has("view", "outside") {
				t.Fatal(child)
			}
			if ProgramAllowed(test.allow[0], contracts.Methods[test.allow[0]], child.Scopes, map[string]any{}) {
				t.Fatal("old grant bypassed live policy")
			}
		})
	}
	for _, scopes := range [][]string{{"policy.admin"}, {"freeze"}, {"unknown"}} {
		if _, err := a.DelegateProgram(ctx, parent, "w", scopes); err == nil {
			t.Fatal("invalid domain accepted", scopes)
		}
	}
	limited := parent
	limited.Scopes = []string{"view", "run"}
	if _, err := a.DelegateProgram(ctx, limited, "w", []string{"network"}); err == nil || err.Error() != "PROGRAM_SCOPE_DENIED" {
		t.Fatal("grant exceeded parent", err)
	}
	policy["network"] = false
	if err := db.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DelegateProgram(ctx, parent, "w", []string{"network"}); err == nil || err.Error() != "PROGRAM_SCOPE_DENIED" {
		t.Fatal("grant exceeded project policy", err)
	}
}
