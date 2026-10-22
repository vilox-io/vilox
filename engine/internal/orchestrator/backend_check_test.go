package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBackendCheckRecordsActualAllowedOriginObservation(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	priv := privacy.New(privacy.NewMemoryKeys())
	ev, err := evidence.New(s, priv)
	if err != nil {
		t.Fatal(err)
	}
	o := &Orchestrator{Store: s, Authority: authority.New(s, ev, priv, nil), Privacy: priv, Evidence: ev}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"tier":"basic"}`) }))
	defer server.Close()
	w := contracts.Workspace{WorkspaceID: "w", BackendOrigins: []string{server.URL}}
	if err = s.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	a := contracts.Attempt{AttemptID: "a", RunID: "r", Lifecycle: "completed", EvidenceComplete: true, Checks: []contracts.CheckResult{{ObligationID: "account", Required: true, Source: "backend", SourceStrength: "http-response", Status: "not_run"}}}
	if err = s.Put(ctx, "attempt", "a", "w", a); err != nil {
		t.Fatal(err)
	}
	c, err := o.checkBackend(ctx, w, a, map[string]any{"obligationId": "account", "path": "/qa/account", "expected": map[string]any{"tier": "basic"}})
	if err != nil || c.Status != "pass" || len(c.EvidenceRefs) != 2 {
		t.Fatal(c, err)
	}
	_, item, err := evidenceRead(t, ev, ctx, c.EvidenceRefs[0], "w", "test", false)
	if err != nil || item.Kind != "backend_response" {
		t.Fatal(item, err)
	}
	if _, err = s.Get(ctx, "attempt", "a", &a); err != nil {
		t.Fatal(err)
	}
	if v := Verdict(a); v.Headline != "pass" {
		t.Fatal(v)
	}
}
