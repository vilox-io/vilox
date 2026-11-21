package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/providers/android"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

type traceCaptureCall struct {
	Kind, RequestID, PlanHash, After string
	Owner                            contracts.NativeNetworkCaptureOwner
	Limit, TimeoutMs                 int64
}

// This is an isolated native HTTP endpoint, not an Engine lifecycle producer.
// Engine allocates every owner/request, admits its FULL intent and validates
// these native receipts through the real Android adapter and Agent transport.
type traceNativeCapture struct {
	mu                                         sync.Mutex
	device                                     contracts.Device
	prepare                                    contracts.NativeNetworkCapturePrepareRequest
	result                                     contracts.NativeNetworkCaptureResult
	operations                                 map[string]contracts.NativeNetworkCaptureOperation
	events                                     []contracts.NativeNetworkCaptureEvent
	calls                                      []traceCaptureCall
	foreignStatus, badEvents, badClosingEvents bool
}

func configureTraceNativeCapture(t *testing.T, h *blackBoxHost, deviceID string) *traceNativeCapture {
	t.Helper()
	d, err := h.authority.Device(t.Context(), deviceID)
	if err != nil || d.PreparationID == "" {
		t.Fatal("trace capture requires the actual Authority preparation", d, err)
	}
	n := &traceNativeCapture{device: d, operations: map[string]contracts.NativeNetworkCaptureOperation{}}
	server := httptest.NewServer(http.HandlerFunc(n.serve))
	t.Cleanup(server.Close)
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	registry := providers.NewRegistry()
	if err := registry.Bind(d, agent); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := agent.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if err := h.network.ConfigureAndroidCapture(netplane.AndroidCaptureConfig{Adapter: android.New("must-not-run-adb-in-trace-test", registry), EngineInstance: "trace-fixture"}); err != nil {
		t.Fatal(err)
	}
	return n
}

func (n *traceNativeCapture) appendEvent(state string) {
	raw := `{"kind":"capture_state","facts":{"state":"` + state + `","detail":"native UTF-8 🙂"}}`
	n.events = append(n.events, contracts.NativeNetworkCaptureEvent{Sequence: strconv.Itoa(len(n.events) + 1), EventJson: raw, Sha256: digest.Hash([]byte(raw))})
	n.result.EventHighWatermark = strconv.Itoa(len(n.events))
}

func (n *traceNativeCapture) serve(w http.ResponseWriter, req *http.Request) {
	kind := strings.TrimPrefix(req.URL.Path, "/v2/network-capture/")
	shape := map[string]string{"routing": "NativeNetworkCaptureRoutingRequest", "prepare": "NativeNetworkCapturePrepareRequest", "consent": "NativeNetworkCaptureMutationRequest", "start": "NativeNetworkCaptureMutationRequest", "status": "NativeNetworkCaptureStatusRequest", "stop": "NativeNetworkCaptureStopRequest", "events": "NativeNetworkCaptureEventsRequest"}[kind]
	raw, err := io.ReadAll(req.Body)
	if err != nil || shape == "" || contracts.Validate(shape, json.RawMessage(raw)) != nil {
		http.Error(w, "invalid native fixture request", http.StatusBadRequest)
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if kind == "routing" {
		var q contracts.NativeNetworkCaptureRoutingRequest
		if contracts.DecodeJSON(raw, &q) != nil || q.DeviceID != n.device.DeviceID || q.PreparationID != n.device.PreparationID {
			http.Error(w, "foreign prepared carrier", http.StatusConflict)
			return
		}
		n.calls = append(n.calls, traceCaptureCall{Kind: kind, Owner: contracts.NativeNetworkCaptureOwner{DeviceID: q.DeviceID, PreparationID: q.PreparationID}})
		_ = json.NewEncoder(w).Encode(contracts.NativeNetworkCaptureRoutingResult{DeviceID: q.DeviceID, PreparationID: q.PreparationID, DnsAddress: "192.0.2.53:53", UnderlyingNetworkHandle: "12345"})
		return
	}
	var q struct {
		ProtocolVersion         string                              `json:"protocolVersion"`
		Owner                   contracts.NativeNetworkCaptureOwner `json:"owner"`
		RequestID               string                              `json:"requestId"`
		AppIDs                  []string                            `json:"appIds"`
		ProxyAddress            string                              `json:"proxyAddress"`
		DnsAddress              string                              `json:"dnsAddress"`
		UnderlyingNetworkHandle string                              `json:"underlyingNetworkHandle"`
		PlanHash                string                              `json:"planHash"`
		After                   string                              `json:"after"`
		Limit                   int64                               `json:"limit"`
		TimeoutMs               int64                               `json:"timeoutMs"`
	}
	if contracts.DecodeJSON(raw, &q) != nil || q.Owner.DeviceID != n.device.DeviceID || q.Owner.PreparationID != n.device.PreparationID {
		http.Error(w, "foreign native owner", http.StatusConflict)
		return
	}
	if kind != "prepare" && q.Owner != n.prepare.Owner {
		http.Error(w, "unknown native plan", http.StatusConflict)
		return
	}
	n.calls = append(n.calls, traceCaptureCall{Kind: kind, Owner: q.Owner, RequestID: q.RequestID, PlanHash: q.PlanHash, After: q.After, Limit: q.Limit, TimeoutMs: q.TimeoutMs})
	if kind == "events" {
		after, _ := strconv.Atoi(q.After)
		if after > len(n.events) {
			http.Error(w, "cursor beyond journal", http.StatusConflict)
			return
		}
		end := min(after+int(q.Limit), len(n.events))
		page := contracts.NativeNetworkCaptureEventsResult{ProtocolVersion: contracts.NativeProtocolVersion, Owner: q.Owner, EventHighWatermark: n.result.EventHighWatermark, Events: append([]contracts.NativeNetworkCaptureEvent{}, n.events[after:end]...), NextAfter: strconv.Itoa(end)}
		if (n.badEvents || n.badClosingEvents && n.result.State == "closed") && len(page.Events) > 0 {
			page.Events[0].Sha256 = strings.Repeat("0", 64)
		}
		_ = json.NewEncoder(w).Encode(page)
		return
	}
	if kind == "status" {
		r := n.result
		r.Operation = n.operations[q.RequestID]
		if n.foreignStatus {
			r.Operation.RequestID = "foreign-native-request"
		}
		_ = json.NewEncoder(w).Encode(r)
		return
	}
	if operation, exists := n.operations[q.RequestID]; exists {
		if operation.Kind != kind || q.Owner != n.prepare.Owner {
			http.Error(w, "request identity conflict", http.StatusConflict)
			return
		}
		r := n.result
		r.Operation = operation
		_ = json.NewEncoder(w).Encode(r)
		return
	}
	switch kind {
	case "prepare":
		if n.prepare.RequestID != "" || contracts.DecodeJSON(raw, &n.prepare) != nil {
			http.Error(w, "native fixture already owned", http.StatusConflict)
			return
		}
		n.result = contracts.NativeNetworkCaptureResult{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: q.Owner.DeviceID, PreparationID: q.Owner.PreparationID, NetworkSessionID: q.Owner.NetworkSessionID, RouteID: q.Owner.RouteID, CaptureID: q.Owner.CaptureID, Generation: q.Owner.Generation, State: "prepared", PlanHash: digest.Hash(raw), ActualApps: []contracts.NativeNetworkCaptureApp{}, ProxyAddress: q.ProxyAddress, DnsAddress: q.DnsAddress, UnderlyingNetworkHandle: q.UnderlyingNetworkHandle, EventHighWatermark: "0"}
		for i, app := range q.AppIDs {
			uid := int64(10100 + i)
			n.result.ActualApps = append(n.result.ActualApps, contracts.NativeNetworkCaptureApp{AppID: app, Uid: &uid})
		}
	case "start", "stop", "consent":
		if q.PlanHash != n.result.PlanHash {
			http.Error(w, "frozen native plan changed", http.StatusConflict)
			return
		}
		if kind == "start" {
			n.result.State = "active"
			n.appendEvent("active")
		} else if kind == "stop" {
			n.result.State, n.result.TunClosed, n.result.ProducersRetired = "closed", true, true
			n.appendEvent("tun_closed")
			n.appendEvent("producers_retired")
		}
	}
	n.result.Operation = contracts.NativeNetworkCaptureOperation{RequestID: q.RequestID, Kind: kind, State: "completed"}
	n.operations[q.RequestID] = n.result.Operation
	_ = json.NewEncoder(w).Encode(n.result)
}

func storedTraceNativeCapture(t *testing.T, h *blackBoxHost, workspace, attemptID string) contracts.AndroidNetworkCapture {
	t.Helper()
	var index struct {
		CaptureID string `json:"captureId"`
	}
	if _, err := h.db.GetInWorkspace(t.Context(), "android_attempt_capture", attemptID, workspace, &index); err != nil {
		t.Fatal(err)
	}
	var record struct {
		Capture contracts.AndroidNetworkCapture `json:"capture"`
	}
	if _, err := h.db.GetInWorkspace(t.Context(), "android_capture", index.CaptureID, workspace, &record); err != nil {
		t.Fatal(err)
	}
	return record.Capture
}

func assertTraceNativeCapture(t *testing.T, h *blackBoxHost, native *traceNativeCapture, workspace, runID, attemptID, state string) contracts.AndroidNetworkCapture {
	t.Helper()
	c := storedTraceNativeCapture(t, h, workspace, attemptID)
	var attempt contracts.Attempt
	if _, err := h.db.GetInWorkspace(t.Context(), "attempt", attemptID, workspace, &attempt); err != nil || attempt.RunID != runID || attempt.BindingID != c.BindingID || c.State != state || c.EventAfter != c.EventHigh {
		t.Fatal("capture was not admitted by its exact attempt", c, attempt, err)
	}
	var binding contracts.Binding
	if _, err := h.db.GetInWorkspace(t.Context(), "binding", c.BindingID, workspace, &binding); err != nil || binding.OwnerID != runID || binding.AttemptID != attemptID || binding.DeviceID != c.Owner.DeviceID || binding.SessionID != c.Owner.NetworkSessionID {
		t.Fatal("native capture escaped its actual binding", c, binding, err)
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err := h.db.GetInWorkspace(t.Context(), "network_endpoint", binding.EndpointID, workspace, &endpoint); err != nil || endpoint.BindingID != c.BindingID || endpoint.RouteID != c.Owner.RouteID || c.SessionID != binding.SessionID || c.NativeResult.ProxyAddress != endpoint.ProxyAddress || c.EngineInstance != "trace-fixture" || len(c.AppIDs) != 1 || c.AppIDs[0] != endpoint.AppID {
		t.Fatal("native plan escaped its frozen attempt route/app", c, endpoint, err)
	}
	var closure contracts.ResourceClosure
	if _, err := h.db.GetInWorkspace(t.Context(), "closure", c.ResourceID, workspace, &closure); err != nil || closure.OwnerID != attemptID || closure.Metadata["bindingId"] != c.BindingID || !closure.Critical || !closure.RequiredForVerdict {
		t.Fatal("native resource has a foreign owner", closure, err)
	}
	if state == "running" {
		if c.NativeResult.State != "active" || c.NativeResult.Operation.Kind != "start" || c.NativeResult.Operation.State != "completed" || c.EventAfter != "1" || c.ProofRef != "" || closure.Status == "closed" {
			t.Fatal("Worker was admitted without native start/journal proof", c, closure)
		}
	} else if closure.Status != "closed" || c.ProofRef == "" || closure.ProofRef != c.ProofRef || c.NativeResult.State != "closed" || !c.NativeResult.TunClosed || !c.NativeResult.ProducersRetired || c.NativeResult.Operation.Kind != "stop" || c.NativeResult.Operation.RequestID != c.StopIntent.RequestID || c.StopIntent.TimeoutMs <= 0 {
		t.Fatal("native retirement lacks original Stop and drained final journal", c, closure)
	}
	native.mu.Lock()
	defer native.mu.Unlock()
	if native.prepare.Owner != c.Owner || !slices.Equal(native.prepare.AppIDs, c.AppIDs) || native.prepare.ProxyAddress != endpoint.ProxyAddress || !slices.Equal(native.result.ActualApps, c.NativeResult.ActualApps) || native.operations[c.NativeResult.Operation.RequestID] != c.NativeResult.Operation {
		t.Fatal("Engine receipt differs from the actual native producer", c, native.prepare, native.result)
	}
	counts := map[string]int{}
	for _, call := range native.calls {
		counts[call.Kind]++
		if call.Kind == "routing" {
			if call.Owner.DeviceID != c.Owner.DeviceID || call.Owner.PreparationID != c.Owner.PreparationID {
				t.Fatal("routing used a foreign native carrier", call, c)
			}
			continue
		}
		if call.Owner != c.Owner || call.Kind == "prepare" && call.RequestID != c.PrepareRequestID || (call.Kind == "start" || call.Kind == "stop") && call.PlanHash != c.NativeResult.PlanHash || call.Kind == "stop" && (call.RequestID != c.StopIntent.RequestID || call.TimeoutMs != c.StopIntent.TimeoutMs) {
			t.Fatal("native call changed its admitted owner/request/plan/budget", call, c)
		}
		if call.Kind == "status" {
			operation, exists := native.operations[call.RequestID]
			if !exists || operation.Kind != "start" && operation.Kind != "stop" {
				t.Fatal("status did not query an original native operation", call)
			}
		}
		if call.Kind == "events" && (call.After == "" || call.Limit < 1 || call.Limit > 100) {
			t.Fatal("journal read lost its explicit cursor/limit", call)
		}
	}
	if counts["routing"] != 1 || counts["prepare"] != 1 || counts["start"] != 1 || counts["consent"] != 0 || state == "closed" && counts["stop"] != 1 || state == "running" && counts["stop"] != 0 {
		t.Fatal("native mutation was bypassed or replayed", counts)
	}
	after, _ := strconv.Atoi(c.EventAfter)
	for _, original := range native.events[:after] {
		var event contracts.NativeNetworkCaptureEvent
		if _, err := h.db.GetInWorkspace(t.Context(), "android_capture_event", c.CaptureID+":"+original.Sequence, workspace, &event); err != nil || event != original {
			t.Fatal("native journal cursor outran exact original UTF-8/SHA bytes", event, original, err)
		}
	}
	t.Log("native capture receipt", state, "captureId", c.CaptureID, "bindingId", c.BindingID, "eventAfter", c.EventAfter, "stopRequestId", c.StopIntent.RequestID, "stopTimeoutMs", c.StopIntent.TimeoutMs, "calls", counts)
	return c
}

func assertTraceNativeCaptureRetained(t *testing.T, h *blackBoxHost, workspace string, c contracts.AndroidNetworkCapture) {
	t.Helper()
	var closure contracts.ResourceClosure
	if _, err := h.db.GetInWorkspace(t.Context(), "closure", c.ResourceID, workspace, &closure); err != nil || closure.Status == "closed" || closure.ProofRef != "" {
		t.Fatal("unconfirmed native facts retired their resource", closure, err)
	}
	var owner struct{ DeviceID, CaptureID, WorkspaceID string }
	if _, err := h.db.Get(t.Context(), "android_capture_owner", c.Owner.DeviceID, &owner); err != nil || owner.DeviceID != c.Owner.DeviceID || owner.CaptureID != c.CaptureID || owner.WorkspaceID != workspace {
		t.Fatal("unconfirmed native facts released the durable device owner", owner, err)
	}
	var event contracts.NativeNetworkCaptureEvent
	if _, err := h.db.GetInWorkspace(t.Context(), "android_capture_event", c.CaptureID+":2", workspace, &event); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("invalid native page was partially committed", event, err)
	}
}

func logTracePreparationDiagnostics(t *testing.T, h *blackBoxHost, workspace string, attempts []contracts.Attempt) {
	t.Helper()
	for _, attempt := range attempts {
		for _, id := range attempt.EvidenceRefs {
			body, item, release, err := h.server.Evidence.ReadOwned(context.Background(), id, workspace)
			if err != nil {
				t.Log("trace diagnostic read error", id, err)
				continue
			}
			if item.Kind == "attempt_preparation" {
				t.Log("original preparation diagnostic", id, string(body))
			}
			release()
		}
	}
}

func TestTraceNativeCaptureUnconfirmedFactsNeverBecomeComplete(t *testing.T) {
	for _, scenario := range []string{"foreign_status_id", "invalid_journal_page", "closed_before_final_journal"} {
		t.Run(scenario, func(t *testing.T) {
			h := newBlackBoxHostWithProvider(t, 0, func(d *testdevice.Multi) providers.Provider { return &traceDeviceProvider{d} })
			h.network.Routes = proxyroute.New(h.db, map[string]proxyroute.Adapter{"android": &traceRoute{}}, "trace-fixture", h.network.ClaimProxyRoute, h.network.VerifyProxyListener)
			workspace := h.workspace(t, scenario)
			if _, err := h.authority.Prepare(t.Context(), "fake-device-1", providers.Preparation{WorkspaceID: workspace}); err != nil {
				t.Fatal(err)
			}
			native := configureTraceNativeCapture(t, h, "fake-device-1")
			session := rpcValue[contracts.NetworkSession](t, h.cli, "network.open", workspace, map[string]any{"deviceId": "fake-device-1", "listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1", "route": map[string]any{"kind": "reverse", "devicePort": 18899}})
			source := `import {test} from '@vilox/test';test('native capture boundary',{requires:{},network:{environment:{}}},async ctx=>{await ctx.app.launch();});`
			if err := os.WriteFile(filepath.Join(h.root, "trace-boundary.vilox.ts"), []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			definition := rpcValue[map[string]any](t, h.cli, "case.collect", workspace, map[string]any{"entryPoints": []string{"trace-boundary.vilox.ts"}})
			version := rpcValue[contracts.CaseVersion](t, h.cli, "case.freeze", workspace, map[string]any{"collectionId": definition["definitionHash"]})
			run := rpcValue[contracts.Run](t, h.cli, "run.start", workspace, map[string]any{"definitionHash": version.DefinitionHash, "deviceIds": []string{"fake-device-1"}, "networkSessions": map[string]string{"fake-device-1": session.SessionID}, "debug": true})
			checkpoint := waitActualDebugCheckpoint(t, h, workspace, run.RunID)
			capture := assertTraceNativeCapture(t, h, native, workspace, run.RunID, checkpoint.AttemptID, "running")
			native.mu.Lock()
			switch scenario {
			case "foreign_status_id":
				native.foreignStatus = true
			case "invalid_journal_page":
				native.appendEvent("observed")
				native.badEvents = true
			case "closed_before_final_journal":
				native.badClosingEvents = true
			}
			native.mu.Unlock()
			if scenario != "closed_before_final_journal" {
				zero := int64(0)
				value, err := h.network.RequestAttempt(t.Context(), workspace, capture.BindingID, contracts.AttemptNetRequestParams{Times: &zero, TimeoutMs: &zero})
				if err == nil || err.Error() != "ANDROID_CAPTURE_UNCONFIRMED" || value.Complete {
					t.Fatal("unconfirmed original native facts proved request absence", value, err)
				}
				unknown := storedTraceNativeCapture(t, h, workspace, checkpoint.AttemptID)
				if unknown.EventAfter != "1" || unknown.ProofRef != "" {
					t.Fatal("invalid receipt/page advanced durable native proof", unknown)
				}
				assertTraceNativeCaptureRetained(t, h, workspace, unknown)
				native.mu.Lock()
				native.foreignStatus, native.badEvents = false, false
				native.mu.Unlock()
			}
			rpcValue[contracts.DebugCheckpointReply](t, h.cli, "debug.resume", workspace, map[string]any{"runId": run.RunID, "attemptId": checkpoint.AttemptID, "checkpointId": checkpoint.CheckpointID, "mode": "continue"})
			finished := h.waitRun(t, workspace, run.RunID)
			if scenario == "closed_before_final_journal" {
				unknown := storedTraceNativeCapture(t, h, workspace, checkpoint.AttemptID)
				if finished.Verdict.Headline == "pass" || unknown.State != "unresolved" || unknown.NativeResult.State != "closed" || !unknown.NativeResult.TunClosed || !unknown.NativeResult.ProducersRetired || unknown.EventAfter != "1" || unknown.EventHigh != "3" || unknown.ProofRef != "" {
					t.Fatal("native closed receipt bypassed final journal proof", finished, unknown)
				}
				assertTraceNativeCaptureRetained(t, h, workspace, unknown)
				report := rpcValue[contracts.RunReport](t, h.cli, "report.get", workspace, map[string]any{"runId": run.RunID})
				logTracePreparationDiagnostics(t, h, workspace, report.Attempts)
				if len(report.Attempts) != 1 || report.Attempts[0].EvidenceComplete {
					t.Fatal("failed final journal lost cleanup diagnostics/incompleteness", report.Attempts)
				}
				native.mu.Lock()
				native.badClosingEvents = false
				native.mu.Unlock()
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				if err := h.network.CloseAttempt(ctx, workspace, session.SessionID, capture.Owner.DeviceID, run.RunID, checkpoint.AttemptID); err != nil {
					t.Fatal("original Stop readback/journal did not retire owned resource", err)
				}
				after := rpcValue[contracts.Run](t, h.cli, "run.status", workspace, map[string]any{"runId": run.RunID})
				originalBytes, _ := json.Marshal(finished)
				afterBytes, _ := json.Marshal(after)
				if string(originalBytes) != string(afterBytes) {
					t.Fatal("late native retirement rewrote sealed run", finished, after)
				}
			}
			closed := assertTraceNativeCapture(t, h, native, workspace, run.RunID, checkpoint.AttemptID, "closed")
			if closed.CaptureID != capture.CaptureID {
				t.Fatal("reconciliation created a replacement native capture", capture, closed)
			}
		})
	}
}
