package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const boundarySecret = "isolated-boundary-secret-7431"

type boundaryKeys struct {
	privacy.KeyStore
	mu          sync.Mutex
	blocked     bool
	afterSecret func()
	afterKey    func()
}

func (k *boundaryKeys) Get(name string) ([]byte, error) {
	k.mu.Lock()
	blocked := k.blocked && name == "secret/token"
	var hook func()
	if name == "secret/token" {
		hook, k.afterSecret = k.afterSecret, nil
	} else if name == "workspace/w" {
		hook, k.afterKey = k.afterKey, nil
	}
	k.mu.Unlock()
	if blocked {
		return nil, errors.New("test keychain unavailable")
	}
	value, err := k.KeyStore.Get(name)
	if hook != nil {
		hook()
	}
	return value, err
}

func boundaryOrchestrator(t *testing.T) (*Orchestrator, *boundaryKeys, contracts.Workspace) {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	keys := &boundaryKeys{KeyStore: privacy.NewMemoryKeys()}
	if err = keys.Set("secret/token", []byte(boundarySecret)); err != nil {
		t.Fatal(err)
	}
	w := contracts.Workspace{WorkspaceID: "w", Root: t.TempDir(), Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{"secretRefs": []any{"keychain:vilox/token"}}, Privacy: map[string]any{"sensitiveHeaders": []string{"X-Private-Account"}}}
	if err = s.Put(context.Background(), "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	// This is a cold Privacy instance. No Secret() warmup is performed.
	priv := privacy.New(keys)
	ev, err := evidence.New(s, priv)
	if err != nil {
		t.Fatal(err)
	}
	return &Orchestrator{Store: s, Evidence: ev, Privacy: priv, Authority: authority.New(s, ev, priv, nil)}, keys, w
}

func TestBackendColdContextMasksWorkerResultAndPersistsProtectedReceipt(t *testing.T) {
	o, _, w := boundaryOrchestrator(t)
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
	for _, forbidden := range []string{boundarySecret, "private-header-placeholder", "credential-placeholder"} {
		if bytes.Contains(encoded, []byte(forbidden)) {
			t.Fatal("worker received protected response data")
		}
	}
	if !bytes.Contains(encoded, []byte("ordinary")) || requests.Load() != 1 {
		t.Fatal("public data changed or request replayed", requests.Load())
	}
	audits, err := o.Store.List(ctx, "audit", "w")
	if err != nil || len(audits) != 1 || bytes.Contains(audits[0], []byte(boundarySecret)) {
		t.Fatal("receipt was not retained safely", err)
	}
}

func TestBackendHostCheckComparesOriginalOnceWhileWorkerNeverReceivesRaw(t *testing.T) {
	o, _, w := boundaryOrchestrator(t)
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
		t.Fatal("host compared a masked placeholder or replayed the exchange", check.Status, requests.Load(), err)
	}
	public, _, err := evidenceRead(t, o.Evidence, ctx, check.EvidenceRefs[0], "w", "viewer", false)
	if err != nil || bytes.Contains(public, []byte(boundarySecret)) {
		t.Fatal("public check evidence exposed original values", err)
	}
	if _, _, err = evidenceRead(t, o.Evidence, ctx, check.EvidenceRefs[1], "w", "viewer", false); err == nil {
		t.Fatal("encrypted original evidence was available without raw scope")
	}
	raw, metadata, err := evidenceRead(t, o.Evidence, ctx, check.EvidenceRefs[1], "w", "approved-test", true)
	if err != nil || !metadata.Encrypted || !metadata.Sensitive || !bytes.Contains(raw, []byte(boundarySecret)) {
		t.Fatal("host check did not retain encrypted original evidence", err)
	}
}

func TestBackendKeychainFailureAfterEffectWithholdsResultWithoutReplay(t *testing.T) {
	o, keys, w := boundaryOrchestrator(t)
	ctx := context.Background()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		keys.mu.Lock()
		keys.blocked = true
		keys.mu.Unlock()
		json.NewEncoder(response).Encode(map[string]any{"created": true, "token": boundarySecret})
	}))
	defer server.Close()
	w.BackendOrigins = []string{server.URL}
	if err := o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	value, err := o.backend(ctx, w, contracts.Attempt{AttemptID: "a"}, map[string]any{"method": "POST", "path": "/qa/create"})
	if err == nil || value != nil || requests.Load() != 1 {
		t.Fatal("result leaked, failure hidden, or effect replayed", requests.Load(), err)
	}
	rows, _ := o.Store.List(ctx, "closure", "w")
	closedEffect, closedTransport, unresolvedResult := false, false, false
	for _, row := range rows {
		var resource contracts.ResourceClosure
		json.Unmarshal(row, &resource)
		switch resource.Kind {
		case "backend_effect":
			closedEffect = resource.Status == "closed"
		case "backend_transport":
			closedTransport = resource.Status == "closed" && resource.Critical
		case "backend_result":
			unresolvedResult = resource.Status == "unresolved" && resource.RequiredForVerdict && !resource.Critical
		}
	}
	if !closedEffect || !closedTransport || !unresolvedResult {
		t.Fatal("effect, transport, and safe-result certainty were conflated", closedEffect, closedTransport, unresolvedResult)
	}
}

func TestBackendDifferentProtectedValuesDoNotBecomeAnEqualPlaceholder(t *testing.T) {
	o, keys, w := boundaryOrchestrator(t)
	ctx := context.Background()
	other := "different-isolated-secret-1638"
	if err := keys.Set("secret/other", []byte(other)); err != nil {
		t.Fatal(err)
	}
	w.Policy["secretRefs"] = []any{"keychain:vilox/token", "keychain:vilox/other"}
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
		t.Fatal("different original values collapsed into a masked pass", check.Status, requests.Load(), err)
	}
}

func TestBackendRejectsPrivacyRevisionAndSecretVersionChangesBeforeEffect(t *testing.T) {
	for _, which := range []string{"policy", "secret version"} {
		t.Run(which, func(t *testing.T) {
			o, keys, w := boundaryOrchestrator(t)
			ctx := context.Background()
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				requests.Add(1)
				response.Write([]byte(`{}`))
			}))
			defer server.Close()
			w.BackendOrigins = []string{server.URL}
			w.Policy["backendSecretFields"] = []any{"token"}
			if err := o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
				t.Fatal(err)
			}
			if which == "policy" {
				keys.afterKey = func() {
					w.Privacy["sensitiveHeaders"] = []string{"Another-Private-Header"}
					if err := o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
						t.Error(err)
					}
				}
			} else {
				keys.afterSecret = func() {
					if err := keys.Set("secret/token", []byte("rotated-before-context-5246")); err != nil {
						t.Error(err)
					}
				}
			}
			value, err := o.backend(ctx, w, contracts.Attempt{AttemptID: "a"}, map[string]any{"method": "POST", "path": "/qa/create", "body": map[string]any{"token": map[string]any{"$secret": "keychain:vilox/token"}}})
			if err == nil || value != nil || requests.Load() != 0 {
				t.Fatal("changed policy or uncovered materialized secret crossed the request boundary", requests.Load(), err)
			}
			rows, _ := o.Store.List(ctx, "closure", "w")
			if len(rows) != 0 || o.Store.DispatchError() != nil {
				t.Fatal("privacy conflict created effects or poisoned unrelated admission", len(rows))
			}
		})
	}
}

func TestBackendSecretMaterializationUsesOnlyWorkspaceContext(t *testing.T) {
	o, _, w := boundaryOrchestrator(t)
	ctx := context.Background()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		var body map[string]any
		if json.NewDecoder(request.Body).Decode(&body) != nil || body["token"] != boundarySecret {
			t.Error("privileged backend did not receive the authorized secret version")
		}
		json.NewEncoder(response).Encode(body)
	}))
	defer server.Close()
	w.BackendOrigins = []string{server.URL}
	w.Policy["backendSecretFields"] = []any{"token"}
	if err := o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	value, err := o.backend(ctx, w, contracts.Attempt{AttemptID: "a"}, map[string]any{"method": "POST", "path": "/qa/create", "body": map[string]any{"token": map[string]any{"$secret": "keychain:vilox/token"}}})
	if err != nil || requests.Load() != 1 || bytes.Contains(evidenceJSON(value), []byte(boundarySecret)) {
		t.Fatal("workspace materialization failed or exposed/replayed the secret", requests.Load(), err)
	}
}

func TestReportAndBriefReprotectSealedPayloadWithoutRewritingHistory(t *testing.T) {
	o, keys, _ := boundaryOrchestrator(t)
	ctx := context.Background()
	sealed := store.Now()
	value := map[string]any{"workspaceId": "w", "sealedAt": sealed, "run": contracts.Run{RunID: "r", WorkspaceID: "w", SealedAt: sealed, Verdict: contracts.Verdict{Headline: "pass", ExitCode: 0}}, "attempts": []any{map[string]any{"message": boundarySecret}}, "headers": map[string]any{"x-private-account": "private-header-placeholder"}}
	payload := evidenceJSON(value)
	original := map[string]any{}
	json.Unmarshal(payload, &original)
	original["manifestHash"] = privacy.Hash(payload)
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
	if err != nil || bytes.Contains(decoded, []byte(boundarySecret)) || bytes.Contains(decoded, []byte("private-header-placeholder")) || privacy.Hash(decoded) != view["manifestHash"] || view["sourceManifestHash"] != privacy.Hash(payload) {
		t.Fatal("derived report concealed plaintext only in base64 or lost its provenance", err)
	}
	path, err := o.Brief(ctx, "w", "r", boundarySecret)
	if err != nil {
		t.Fatal(err)
	}
	brief, err := os.ReadFile(path)
	if err != nil || bytes.Contains(brief, []byte(boundarySecret)) || bytes.Contains(brief, []byte(base64.StdEncoding.EncodeToString(payload))) {
		t.Fatal("brief exposed old sealed payload", err)
	}
	var saved map[string]any
	if _, err = o.Store.Get(ctx, "report", "r", &saved); err != nil || !bytes.Equal(evidenceJSON(saved), before) {
		t.Fatal("original report or verdict was rewritten", err)
	}
	keys.mu.Lock()
	keys.blocked = true
	keys.mu.Unlock()
	if report, err := o.Report(ctx, "w", "r"); err == nil || report != nil {
		t.Fatal("unavailable Keychain fell back to the original sealed bytes")
	}
	if path, err := o.Brief(ctx, "w", "r", "a"); err == nil || path != "" {
		t.Fatal("unavailable Keychain produced a plaintext brief")
	}
}

func TestCheckMessagesUseColdWorkspaceContextAtPersistenceAndReturn(t *testing.T) {
	o, _, w := boundaryOrchestrator(t)
	ctx := context.Background()
	a := contracts.Attempt{AttemptID: "a", RunID: "r", Checks: []contracts.CheckResult{{ObligationID: "public", Source: "ui", SourceStrength: "platform-tree", Status: "not_run", Required: true}}}
	if err := o.Store.Put(ctx, "attempt", "a", "w", a); err != nil {
		t.Fatal(err)
	}
	check, err := o.recordCheck(ctx, w, a, "public", "ui", "platform-tree", "pass", nil, "known text: "+boundarySecret)
	if err != nil || strings.Contains(check.Message, boundarySecret) {
		t.Fatal("returned check message was not protected", err)
	}
	if _, err = o.Store.Get(ctx, "attempt", "a", &a); err != nil || strings.Contains(a.Checks[0].Message, boundarySecret) {
		t.Fatal("check message persisted in plaintext", err)
	}
}

func TestMaskedTextChecksAreUnverifiedButUnrelatedPublicIDRemainsVerifiable(t *testing.T) {
	o, _, w := boundaryOrchestrator(t)
	ctx := context.Background()
	w.Privacy["sensitiveSelectors"] = []any{map[string]any{"id": "greeting"}}
	if err := o.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	o.Authority = authority.New(o.Store, o.Evidence, o.Privacy, []providers.Provider{p})
	if _, err = o.Authority.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = o.Authority.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	hold, err := o.Authority.Acquire(ctx, "w", "fake-device", "test-desktop", "manual")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Authority.Release(ctx, "w", hold.HoldID)
	a := contracts.Attempt{AttemptID: "a", RunID: "r", DeviceID: "fake-device", HoldID: hold.HoldID, Checks: []contracts.CheckResult{}}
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
		{"private-text", "text", "[masked]", "unverified", map[string]any{"id": "greeting"}},
		{"private-selector", "visible", "", "unverified", map[string]any{"id": "greeting", "text": "你好，林同学"}},
		{"public-id", "visible", "", "pass", map[string]any{"id": "login"}},
	} {
		check, err := o.checkUI(ctx, w, a, map[string]any{"obligationId": item.id, "matcher": item.matcher, "expected": item.expected, "selector": item.selector})
		if err != nil || check.Status != item.want {
			t.Fatal("masked text guessed or public id unnecessarily downgraded", item.id, check.Status, err)
		}
	}
}
