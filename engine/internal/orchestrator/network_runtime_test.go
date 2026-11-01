package orchestrator

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
)

func TestAttemptDynamicNetworkUsesRealProxyFactsAndNetworkVerdict(t *testing.T) {
	base, run, hold, session, _ := managedNetworkFixture(t, nil)
	o := New(base.Store, base.Authority, authz.New(base.Store), base.Authority.Evidence, base.Net, nil)
	ctx := context.Background()
	run.DefinitionHash = "dynamic-definition"
	definition := workersup.Definition{DefinitionHash: run.DefinitionHash, WorkspaceID: "w", Config: map[string]any{
		"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}},
	}}
	if err := o.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	if err := o.Store.Put(ctx, "definition", definition.DefinitionHash, "w", definition); err != nil {
		t.Fatal(err)
	}
	attemptID := "dynamic-network-attempt"
	a := contracts.Attempt{AttemptID: attemptID, RunID: run.RunID, DefinitionHash: definition.DefinitionHash, DeviceID: hold.DeviceID,
		HoldID: hold.HoldID, EpochAtStart: hold.Epoch, Lifecycle: "running",
		Checks: []contracts.CheckResult{
			{ObligationID: "request", Source: "network", SourceStrength: "route-only", Method: "deterministic", Required: true, Status: "not_run"},
			{ObligationID: "absent", Source: "network", SourceStrength: "route-only", Method: "deterministic", Required: true, Status: "not_run"},
			{ObligationID: "strong", Source: "network", SourceStrength: "target-app", Method: "deterministic", Required: true, Status: "not_run"},
		}}
	if err := o.registerAttempt(ctx, run, a); err != nil {
		t.Fatal(err)
	}
	binding, err := o.Net.ActivateRun(ctx, "w", hold.DeviceID, run.RunID, session.SessionID, attemptID,
		contracts.NetworkEndpointClient{AppID: "dev.vilox.fixture", DefinitionHash: definition.DefinitionHash, ClientGeneration: hold.HoldID}, "capture", nil, contracts.NetworkEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	a.BindingID = binding.BindingID
	if err = o.Store.Put(ctx, "attempt", a.AttemptID, "w", a); err != nil {
		t.Fatal(err)
	}
	p := authz.Principal{Kind: "worker", AttemptID: attemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
	call := func(operation string, params map[string]any) any {
		t.Helper()
		value, err := o.Op(ctx, p, "w", attemptID, operation, params)
		if err != nil {
			t.Fatalf("%s: %v", operation, err)
		}
		return value
	}
	registered := call("net.mock", map[string]any{"rules": []any{map[string]any{
		"id": "profile", "method": "POST", "path": "/profile", "action": "mock", "status": 200,
		"headers": map[string]any{"content-type": []any{"application/json"}}, "body": `{"ok":true}`,
	}}}).(contracts.NetworkMockRegistration)
	endpoint, err := o.Net.ProxyEndpoint(ctx, "w", session.SessionID, hold.DeviceID, run.RunID, binding.BindingID)
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := url.Parse("http://" + endpoint.ProxyAddress)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport}
	response, err := client.Post("http://fixture.invalid/profile?q=vilox", "application/json", strings.NewReader(`{"name":"user"}`))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || string(body) != `{"ok":true}` {
		t.Fatalf("real proxy did not apply dynamic rule: %s, %v", body, err)
	}
	matcher := map[string]any{"path": "/profile", "method": "POST", "query": map[string]any{"q": "vilox"}}
	result := call("net.request", map[string]any{"match": matcher, "times": 1, "timeoutMs": 1000, "obligationId": "request"}).(contracts.NetworkRequestResult)
	if result.Count != 1 || !result.Complete || result.Check == nil || result.Check.Status != "pass" || result.Check.Source != "network" ||
		result.Check.Assertion == nil || result.Check.Assertion.NetworkRequest == nil || result.Requests[0].Flow.RulesHash != registered.RulesHash {
		t.Fatalf("network truth or executed matcher lost: %+v", result)
	}
	if err = contracts.Validate("NetworkRequestResult", result); err != nil {
		t.Fatal(err)
	}
	captured := call("net.capture", map[string]any{"match": matcher, "timeoutMs": 0, "decode": map[string]any{"format": "json"}}).(contracts.NetworkCapturedRequest)
	encoded, _ := json.Marshal(captured.Decoded)
	if string(encoded) != `{"name":"user"}` || len(captured.EvidenceRefs) == 0 || !captured.Flow.RequestComplete {
		t.Fatalf("capture did not return original complete request: %+v", captured)
	}
	absent := call("net.request", map[string]any{"match": map[string]any{"path": "/absent"}, "times": 0, "timeoutMs": 0, "obligationId": "absent"}).(contracts.NetworkRequestResult)
	if absent.Count != 0 || absent.Check == nil || absent.Check.Status != "pass" || absent.Check.SourceStrength != "route-only" {
		t.Fatal("explicit zero request assertion lost its read window", absent)
	}
	strong := call("net.request", map[string]any{"match": matcher, "times": 1, "timeoutMs": 0, "obligationId": "strong"}).(contracts.NetworkRequestResult)
	if strong.Check == nil || strong.Check.Status != "unverified" {
		t.Fatal("route-only request was promoted to verified App identity", strong)
	}
	removed := call("net.unmock", map[string]any{"mockId": registered.MockID}).(contracts.NetworkMockMutation)
	if removed.Version == registered.Version || removed.RulesHash == registered.RulesHash {
		t.Fatal("removal did not produce a new effective rule snapshot", removed)
	}
	var saved contracts.Attempt
	if _, err = o.Store.GetInWorkspace(ctx, "attempt", attemptID, "w", &saved); err != nil || len(saved.EvidenceRefs) == 0 || saved.Checks[0].Source != "network" {
		t.Fatal("network evidence/check did not persist in the actual attempt", saved, err)
	}
	foreign := p
	foreign.AttemptID = "other-attempt"
	if _, err = o.Op(ctx, foreign, "w", attemptID, "net.unmock", map[string]any{"mockId": registered.MockID}); err == nil {
		t.Fatal("another attempt could change this binding")
	}
	run.CancelRequested = true
	if err = o.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	if _, err = o.Op(ctx, p, "w", attemptID, "net.mock", map[string]any{"rules": []any{}}); err == nil {
		t.Fatal("cancelled attempt admitted a new dynamic rule")
	}
}
