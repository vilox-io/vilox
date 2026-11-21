package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"testing"
)

func TestReportFreezesCanonicalMockAssetAndOriginalGeneration(t *testing.T) {
	ctx := context.Background()
	o, workspace := boundaryOrchestrator(t)
	db, ev := o.Store, o.Evidence
	network := netplane.New(db, ev)
	o.Net = network
	defer network.Close()
	attachManagedNetworkDevice(t, o, "fake-device")
	run := contracts.Run{RunID: "r", WorkspaceID: "w", DefinitionHash: "definition", Kind: "exploration", DeviceIDs: []string{"fake-device"}, Lifecycle: "running", Assignments: []contracts.RunCellAssignment{{CellID: "mock-cell", DeviceID: "fake-device", State: "pending", AttemptIDs: []string{}}}}
	if err := db.Batch(ctx, []store.Doc{{Kind: "run", ID: run.RunID, Workspace: "w", Value: run}, {Kind: "run_native_scope", ID: run.RunID, Workspace: "w", Value: emptyNativeScope(run)}}, "fixture", run.RunID, nil); err != nil {
		t.Fatal(err)
	}
	hold, err := o.Authority.Acquire(ctx, "w", run.DeviceIDs[0], run.RunID, "run")
	if err != nil {
		t.Fatal(err)
	}
	if err = o.recordRunHold(ctx, run, hold); err != nil {
		t.Fatal(err)
	}
	rules := []netplane.Rule{{ID: "rule", Action: "mock", State: &contracts.NetworkMockStateSpec{StateID: "shared", Sequence: []contracts.NetworkMockStep{{Count: 1, Response: contracts.NetworkMockResponse{Status: 200, Body: "first"}}}, Exhaustion: "repeatLast"}}}
	session, err := network.Open(ctx, netplane.Session{WorkspaceID: "w", DeviceID: hold.DeviceID, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "managed-principal"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	run.NetworkSessions = map[string]string{hold.DeviceID: session.SessionID}
	if err = db.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	network.Routes = proxyroute.New(db, map[string]proxyroute.Adapter{"android": &managedRouteProbe{}}, "fixture", network.ClaimProxyRoute, network.VerifyProxyListener)
	device, err := o.Authority.Device(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = network.PrepareProxyRoute(ctx, "w", session.SessionID, device, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 18899}); err != nil {
		t.Fatal(err)
	}
	if _, err = network.Borrow(ctx, "w", session.SessionID, hold.DeviceID, run.RunID); err != nil {
		t.Fatal(err)
	}
	attempt := registerManagedNetworkAttempt(t, o, run, hold, "a")
	if _, err := db.GetInWorkspace(ctx, "run", run.RunID, "w", &run); err != nil {
		t.Fatal(err)
	}
	binding, err := network.ActivateRun(ctx, "w", hold.DeviceID, run.RunID, session.SessionID, attempt.AttemptID, contracts.NetworkEndpointClient{AppID: workspace.Apps["android"], DefinitionHash: run.DefinitionHash, ClientGeneration: hold.HoldID}, "canonical-mock", rules, contracts.NetworkEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	if binding.BindingID == session.BindingID || binding.OwnerScope != "run" || binding.OwnerID != run.RunID || binding.AttemptID != "a" || binding.DeviceID != hold.DeviceID || len(binding.MockStates) != 1 || binding.RuleRevision == session.RuleRevision {
		t.Fatal("run did not acquire its own binding and canonical rule origin", binding)
	}
	attempt.BindingID = binding.BindingID
	if err = db.Put(ctx, "attempt", attempt.AttemptID, "w", attempt); err != nil {
		t.Fatal(err)
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err = db.GetInWorkspace(ctx, "network_endpoint", binding.EndpointID, "w", &endpoint); err != nil || endpoint.RunID != run.RunID || endpoint.AttemptID != attempt.AttemptID || endpoint.DeviceID != hold.DeviceID || endpoint.ClientGeneration != hold.HoldID {
		t.Fatal("attempt endpoint lost the acquired owner tuple", endpoint, err)
	}
	proxy, err := url.Parse("http://" + endpoint.HostAddress)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport}).Get("http://mock.invalid/value")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || string(body) != "first" {
		t.Fatal("request did not execute the attempt's mock program", response.StatusCode, string(body), err)
	}
	if err = network.CloseAttempt(ctx, "w", session.SessionID, hold.DeviceID, run.RunID, attempt.AttemptID); err != nil {
		t.Fatal(err)
	}
	if _, err = network.CloseRun(ctx, "w", session.SessionID, hold.DeviceID, run.RunID); err != nil {
		t.Fatal(err)
	}
	assertManagedNetworkCaptureClosed(t, o, attempt)
	if err := o.retireAttemptOperations(ctx, "w", attempt); err != nil {
		t.Fatal(err)
	}
	if err = o.retireDeviceExecution(ctx, "w", hold); err != nil {
		t.Fatal(err)
	}
	if err = o.Authority.Release(ctx, "w", hold.HoldID); err != nil {
		t.Fatal(err)
	}
	var originalBinding json.RawMessage
	if _, err = db.GetInWorkspace(ctx, "binding", binding.BindingID, "w", &originalBinding); err != nil {
		t.Fatal(err)
	}
	var closedBinding contracts.Binding
	if err = contracts.DecodeJSON(originalBinding, &closedBinding); err != nil || closedBinding.State != "sealed" || closedBinding.Ready || closedBinding.AttemptID != attempt.AttemptID || closedBinding.RuleRevision != binding.RuleRevision {
		t.Fatal("actual attempt producer did not close before report sealing", closedBinding, err)
	}
	originalRules, err := network.BindingRules(ctx, "w", binding.BindingID)
	if err != nil || !reflect.DeepEqual(originalRules, rules) {
		t.Fatal("executed canonical rules were not retained", originalRules, err)
	}
	run.Lifecycle, run.SealedAt = "finished", store.Now()
	attempt.Lifecycle, attempt.SealedAt = "completed", store.Now()
	if err = db.Put(ctx, "attempt", attempt.AttemptID, "w", attempt); err != nil {
		t.Fatal(err)
	}
	if err = o.sealReport(ctx, run); err != nil {
		t.Fatal(err)
	}
	var report map[string]any
	if _, err = db.Get(ctx, "report", "r", &report); err != nil {
		t.Fatal(err)
	}
	original := report["sealedPayloadBase64"].(string)
	raw, err := base64.StdEncoding.DecodeString(original)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		NetworkRuleRevisions    []string                           `json:"networkRuleRevisions"`
		MockStateSnapshots      []contracts.NetworkMockSnapshot    `json:"mockStateSnapshots"`
		NetworkBindingSnapshots []contracts.NetworkBindingSnapshot `json:"networkBindingSnapshots"`
	}
	if err = json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.NetworkRuleRevisions) != 1 || payload.NetworkRuleRevisions[0] != binding.RuleRevision || len(payload.MockStateSnapshots) != 1 || len(payload.MockStateSnapshots[0].States) != 1 || payload.MockStateSnapshots[0].BindingID != binding.BindingID || payload.MockStateSnapshots[0].RuleRevision != binding.RuleRevision || payload.MockStateSnapshots[0].States[0].GlobalAllocated != "1" || payload.MockStateSnapshots[0].States[0].BindingAllocated != "1" || payload.MockStateSnapshots[0].AsOf == "" {
		t.Fatal(payload)
	}
	pin := binding.MockStates[0]
	if payload.MockStateSnapshots[0].States[0].StateRef != pin.StateRef || payload.MockStateSnapshots[0].States[0].Generation != pin.Generation || pin.StateRef == session.MockStates[0].StateRef {
		t.Fatal("report borrowed manual state instead of the executed generation", payload.MockStateSnapshots)
	}
	if len(payload.NetworkBindingSnapshots) != 1 || payload.NetworkBindingSnapshots[0].BindingID != binding.BindingID || payload.NetworkBindingSnapshots[0].AttemptID != attempt.AttemptID || payload.NetworkBindingSnapshots[0].Sha256 != digest.Hash(originalBinding) || payload.NetworkBindingSnapshots[0].BodyBase64 != base64.StdEncoding.EncodeToString(originalBinding) {
		t.Fatal("report did not freeze the actual attempt binding bytes", payload.NetworkBindingSnapshots)
	}
	reset, err := network.ResetMockState(ctx, "w", pin.StateRef, pin.Generation)
	if err != nil || reset.Generation.Generation == pin.Generation || reset.Generation.Allocated != "0" {
		t.Fatal("live head did not advance independently of the original report", reset, err)
	}
	originalState, err := network.MockState(ctx, "w", pin.StateRef, pin.Generation)
	if err != nil || originalState.Generation.Allocated != "1" {
		t.Fatal("reset rewrote the executed generation", originalState, err)
	}
	if manualState, err := network.MockState(ctx, "w", session.MockStates[0].StateRef, session.MockStates[0].Generation); err != nil || manualState.Generation.Allocated != "0" {
		t.Fatal("attempt request was charged to the manual state", manualState, err)
	}
	if afterRules, err := network.BindingRules(ctx, "w", binding.BindingID); err != nil || !reflect.DeepEqual(afterRules, originalRules) {
		t.Fatal("reset rewrote the canonical executed rules", afterRules, err)
	}
	if _, err = db.Get(ctx, "report", "r", &report); err != nil || report["sealedPayloadBase64"] != original {
		t.Fatal("report followed live head", err)
	}
}
