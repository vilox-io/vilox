package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

const boundarySecret = "isolated-boundary-secret-7431"

func boundaryOrchestrator(t *testing.T) (*Orchestrator, contracts.Workspace) {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	w := contracts.Workspace{WorkspaceID: "w", Root: t.TempDir(), Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}
	if err = s.Put(context.Background(), "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(s)
	if err != nil {
		t.Fatal(err)
	}
	return &Orchestrator{Store: s, Evidence: ev, Authority: authority.New(s, ev, nil)}, w
}

func TestBackendPreservesOriginalResponseAndAuditWithoutReplay(t *testing.T) {
	o, w := boundaryOrchestrator(t)
	ctx := context.Background()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		json.NewEncoder(response).Encode(map[string]any{"token": boundarySecret, "headers": map[string]string{"x-private-account": "private-header-placeholder", "Authorization": "credential-placeholder", "Public": "ordinary"}})
	}))
	defer server.Close()
	w.BackendOrigins = []string{server.URL}
	if err := o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	value, err := o.backend(ctx, w, contracts.Attempt{AttemptID: "a"}, map[string]any{"method": "POST", "path": "/qa/" + boundarySecret})
	if err != nil {
		t.Fatal(err)
	}
	encoded := evidenceJSON(value)
	for _, original := range []string{boundarySecret, "private-header-placeholder", "credential-placeholder"} {
		if !bytes.Contains(encoded, []byte(original)) {
			t.Fatal("worker response lost original data")
		}
	}
	if !bytes.Contains(encoded, []byte("ordinary")) || requests.Load() != 1 {
		t.Fatal("public data changed or request replayed", requests.Load())
	}
	events, err := o.Store.Events(ctx, 0, "w", 100)
	if err != nil {
		t.Fatal(err)
	}
	receipts := 0
	for _, event := range events {
		if event.Kind == "backend.receipt" {
			receipts++
			if !bytes.Contains(evidenceJSON(event.Data), []byte(boundarySecret)) {
				t.Fatal("receipt lost original path", event)
			}
		}
	}
	if receipts != 1 {
		t.Fatal("backend receipt missing or duplicated", receipts)
	}

}

func TestBackendCheckComparesAndRetainsOriginalOnce(t *testing.T) {
	o, w := boundaryOrchestrator(t)
	ctx := context.Background()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		json.NewEncoder(response).Encode(map[string]any{"token": boundarySecret})
	}))
	defer server.Close()
	w.BackendOrigins = []string{server.URL}
	if err := o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	a := contracts.Attempt{AttemptID: "a", RunID: "r", Lifecycle: "running", Checks: []contracts.CheckResult{{ObligationID: "token", Source: "backend", SourceStrength: "http-response", Required: true, Status: "not_run"}}}
	if err := o.Store.Put(ctx, "attempt", "a", "w", a); err != nil {
		t.Fatal(err)
	}
	check, err := o.checkBackend(ctx, w, a, map[string]any{"obligationId": "token", "path": "/qa/account", "expected": map[string]any{"token": boundarySecret}})
	if err != nil || check.Status != "pass" || requests.Load() != 1 || len(check.EvidenceRefs) != 2 {
		t.Fatal("backend check lost original evidence or replayed the exchange", check.Status, requests.Load(), err)
	}
	for _, ref := range check.EvidenceRefs {
		raw, _, err := evidenceRead(t, o.Evidence, ctx, ref, "w")
		if err != nil || !bytes.Contains(raw, []byte(boundarySecret)) {
			t.Fatal("original check evidence missing", ref, err)
		}
	}

}

func TestBackendDifferentOriginalValuesRemainUnequal(t *testing.T) {
	o, w := boundaryOrchestrator(t)
	ctx := context.Background()
	other := "different-isolated-secret-1638"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		json.NewEncoder(response).Encode(map[string]any{"token": boundarySecret})
	}))
	defer server.Close()
	w.BackendOrigins = []string{server.URL}
	if err := o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	a := contracts.Attempt{AttemptID: "a", RunID: "r", Lifecycle: "running", Checks: []contracts.CheckResult{{ObligationID: "different", Source: "backend", SourceStrength: "http-response", Required: true, Status: "not_run"}}}
	if err := o.Store.Put(ctx, "attempt", "a", "w", a); err != nil {
		t.Fatal(err)
	}
	check, err := o.checkBackend(ctx, w, a, map[string]any{"obligationId": "different", "path": "/qa/account", "expected": map[string]any{"token": other}})
	if err != nil || check.Status != "fail" || requests.Load() != 1 {
		t.Fatal("different original values compared equal", check.Status, requests.Load(), err)
	}
}

func TestBackendSendsAndReturnsOriginalBody(t *testing.T) {
	o, w := boundaryOrchestrator(t)
	ctx := context.Background()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		var body map[string]any
		if json.NewDecoder(request.Body).Decode(&body) != nil || body["token"] != boundarySecret {
			t.Error("backend did not receive original request data")
		}
		json.NewEncoder(response).Encode(body)
	}))
	defer server.Close()
	w.BackendOrigins = []string{server.URL}
	if err := o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	value, err := o.backend(ctx, w, contracts.Attempt{AttemptID: "a"}, map[string]any{"method": "POST", "path": "/qa/create", "body": map[string]any{"token": boundarySecret}})
	if err != nil || requests.Load() != 1 || !bytes.Contains(evidenceJSON(value), []byte(boundarySecret)) {
		t.Fatal("request data changed or request replayed", requests.Load(), err)
	}
}

func TestReportAndBriefPreserveSealedPayloadWithoutRewritingHistory(t *testing.T) {
	o, _ := boundaryOrchestrator(t)
	ctx := context.Background()
	sealed := store.Now()
	value := map[string]any{"workspaceId": "w", "sealedAt": sealed, "run": contracts.Run{RunID: "r", WorkspaceID: "w", SealedAt: sealed, Verdict: contracts.Verdict{Headline: "pass", ExitCode: 0}}, "attempts": []any{map[string]any{"message": boundarySecret}}, "headers": map[string]any{"x-private-account": "private-header-placeholder"}}
	payload := evidenceJSON(value)
	original := map[string]any{}
	json.Unmarshal(payload, &original)
	original["manifestHash"] = digest.Hash(payload)
	original["sealedPayloadBase64"] = base64.StdEncoding.EncodeToString(payload)
	if err := o.Store.Put(ctx, "report", "r", "w", original); err != nil {
		t.Fatal(err)
	}
	before := evidenceJSON(original)
	view, err := o.Report(ctx, "w", "r")
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(view["sealedPayloadBase64"].(string))
	if err != nil || !bytes.Equal(decoded, payload) || digest.Hash(decoded) != view["manifestHash"] {
		t.Fatal("report bytes or manifest identity changed", err)
	}
	path, err := o.Brief(ctx, "w", "r", boundarySecret)
	if err != nil {
		t.Fatal(err)
	}
	brief, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(brief, []byte(boundarySecret)) {
		t.Fatal("brief lost original content", err)
	}
	var saved map[string]any
	if _, err = o.Store.Get(ctx, "report", "r", &saved); err != nil || !bytes.Equal(evidenceJSON(saved), before) {
		t.Fatal("original report or verdict was rewritten", err)
	}

}

func TestCheckMessagesPreserveOriginalAtPersistenceAndReturn(t *testing.T) {
	o, w := boundaryOrchestrator(t)
	ctx := context.Background()
	a := contracts.Attempt{AttemptID: "a", RunID: "r", Checks: []contracts.CheckResult{{ObligationID: "public", Source: "ui", SourceStrength: "platform-tree", Status: "not_run", Required: true}}}
	if err := o.Store.Put(ctx, "attempt", "a", "w", a); err != nil {
		t.Fatal(err)
	}
	check, err := o.recordCheck(ctx, w, a, "public", "ui", "platform-tree", "pass", nil, "known text: "+boundarySecret)
	if err != nil || !strings.Contains(check.Message, boundarySecret) {
		t.Fatal("returned check message lost original content", err)
	}
	if _, err = o.Store.Get(ctx, "attempt", "a", &a); err != nil || !strings.Contains(a.Checks[0].Message, boundarySecret) {
		t.Fatal("persisted check message lost original content", err)
	}
}

func TestOriginalTextAndPublicIDRemainVerifiable(t *testing.T) {
	o, w := boundaryOrchestrator(t)
	ctx := context.Background()
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	o.Authority = authority.New(o.Store, o.Evidence, []providers.Provider{p})
	if _, err = o.Authority.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = o.Authority.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	hold, err := o.Authority.Acquire(ctx, "w", "fake-device", "r", "run")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Authority.Release(ctx, "w", hold.HoldID)
	if err := o.Store.Put(ctx, "run", "r", "w", contracts.Run{RunID: "r", WorkspaceID: "w", Kind: "exploration", DefinitionHash: "original"}); err != nil {
		t.Fatal(err)
	}
	if err := o.Store.Put(ctx, "exploration_definition", "original", "w", ExplorationDefinition{Workspace: w}); err != nil {
		t.Fatal(err)
	}
	a := contracts.Attempt{AttemptID: "a", RunID: "r", DefinitionHash: "original", DeviceID: "fake-device", HoldID: hold.HoldID, Lifecycle: "running", Checks: []contracts.CheckResult{}}
	for _, id := range []string{"private-text", "private-selector", "public-id"} {
		a.Checks = append(a.Checks, contracts.CheckResult{ObligationID: id, Source: "ui", SourceStrength: "platform-tree", Required: true, Status: "not_run"})
	}
	if err = o.Store.Put(ctx, "attempt", "a", "w", a); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		id, matcher, expected, want string
		selector                    map[string]any
	}{
		{"private-text", "text", "你好，林同学", "pass", map[string]any{"id": "greeting"}},
		{"private-selector", "visible", "", "pass", map[string]any{"id": "greeting", "text": "你好，林同学"}},
		{"public-id", "visible", "", "pass", map[string]any{"id": "login"}},
	} {
		check, err := o.checkUI(ctx, w, a, map[string]any{"obligationId": item.id, "matcher": item.matcher, "expected": item.expected, "selector": item.selector})
		if err != nil || check.Status != item.want {
			t.Fatal("original text or public ID check failed", item.id, check.Status, err)
		}
	}
}
