package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

type traceDeviceProvider struct{ *testdevice.Multi }

func (p *traceDeviceProvider) Discover(ctx context.Context, selected ...contracts.Device) (providers.Discovery, error) {
	result, err := p.Multi.Discover(ctx, selected...)
	for index := range result.Devices {
		result.Devices[index].DebugTarget = "trace-fixture"
	}
	return result, err
}
func (p *traceDeviceProvider) ExecutePreparation(ctx context.Context, record contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	result, err := p.Multi.ExecutePreparation(ctx, record, index)
	result.Device.DebugTarget = "trace-fixture"
	return result, err
}

// The device and its native capture/route are test doubles. Worker HTTP bytes
// traverse the real managed proxy listener and its actual evidence publisher.
type traceRoute struct{}

func (*traceRoute) PlanProxyRoute(context.Context, contracts.Device, string, int64) (map[string]string, error) {
	return map[string]string{"fixture": "reverse"}, nil
}
func (*traceRoute) ProxyPorts(context.Context, contracts.Device) (map[int]bool, error) {
	return nil, nil
}
func (*traceRoute) OpenProxyRoute(_ context.Context, r proxyroute.Route) (string, error) {
	return proxyroute.Proof("trace-fixture-open", r), nil
}
func (*traceRoute) CloseProxyRoute(_ context.Context, r proxyroute.Route, _ contracts.Device, beforeDispatch func() error) (string, error) {
	if r.Kind == "reverse" {
		if err := beforeDispatch(); err != nil {
			return "", err
		}
	}
	return proxyroute.Proof("trace-fixture-closed", r), nil
}
func (*traceRoute) ConfirmProxyRouteAbsent(_ context.Context, r proxyroute.Route) (string, error) {
	return proxyroute.Proof("trace-fixture-absent", r), nil
}
func (*traceRoute) VerifyProxyRoute(context.Context, proxyroute.Route) error { return nil }

func TestRunTraceRealWorkerNetworkAndDebugHistoryThroughCLIAndStdio(t *testing.T) {
	h := newBlackBoxHostWithProvider(t, 0, func(devices *testdevice.Multi) providers.Provider { return &traceDeviceProvider{devices} })
	h.network.Routes = proxyroute.New(h.db, map[string]proxyroute.Adapter{"android": &traceRoute{}}, "trace-fixture", h.network.ClaimProxyRoute, h.network.VerifyProxyListener)
	workspace := h.workspace(t, "real timeline")
	var policy contracts.Workspace
	if _, err := h.db.Get(context.Background(), "workspace", workspace, &policy); err != nil {
		t.Fatal(err)
	}
	policy.Policy["mcp"] = map[string]any{"view": true}
	if err := h.db.Put(context.Background(), "workspace", workspace, workspace, policy); err != nil {
		t.Fatal(err)
	}
	if _, err := h.authority.Prepare(context.Background(), "fake-device-1", providers.Preparation{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
	capture := configureTraceNativeCapture(t, h, "fake-device-1")
	var hits atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"original":"wire🙂"}`)
	}))
	defer origin.Close()
	rpcValue[contracts.Workspace](t, h.desktop, "workspace.update", workspace, map[string]any{"backendOrigins": []string{origin.URL}})
	session := rpcValue[contracts.NetworkSession](t, h.desktop, "network.open", workspace, map[string]any{"deviceId": "fake-device-1", "listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1", "route": map[string]any{"kind": "reverse", "devicePort": 18899}})
	target, _ := json.Marshal(origin.URL + "/trace")
	source := `import http from 'node:http';import {test,expect} from '@vilox/test';
test('actual native and network trace',{requires:{greeting:'ui'},network:{environment:{}}},async ctx=>{
 await ctx.app.launch();
 await expect(ctx.app.getByTestId('greeting'),'greeting').toHaveText('你好，林同学');
 const endpoint=await ctx.net.proxy();const proxy=new URL('http://'+endpoint.proxyAddress);const target=` + string(target) + `;
 await new Promise<void>((resolve,reject)=>{const request=http.request({hostname:proxy.hostname,port:proxy.port,path:target,method:'GET',agent:false,signal:ctx.signal,headers:{host:new URL(target).host}},response=>{response.resume();response.on('error',reject);response.on('end',resolve);});request.on('error',reject);request.end();});
 const captured=await ctx.net.capture({path:'/trace'},{timeoutMs:3000});
 if(captured.flow.status!==200||!captured.evidenceRefs.length)throw Error('REAL_FLOW_NOT_CAPTURED');
});`
	if err := os.WriteFile(filepath.Join(h.root, "trace.vilox.ts"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	definition := rpcValue[map[string]any](t, h.cli, "case.collect", workspace, map[string]any{"entryPoints": []string{"trace.vilox.ts"}})
	version := rpcValue[contracts.CaseVersion](t, h.cli, "case.freeze", workspace, map[string]any{"collectionId": definition["definitionHash"]})
	run := rpcValue[contracts.Run](t, h.cli, "run.start", workspace, map[string]any{"definitionHash": version.DefinitionHash, "deviceIds": []string{"fake-device-1"}, "networkSessions": map[string]string{"fake-device-1": session.SessionID}, "debug": true})
	t.Cleanup(func() {
		if t.Failed() {
			if report, err := h.cli.Call(context.Background(), "report.get", workspace, map[string]any{"runId": run.RunID}); err == nil {
				var value contracts.RunReport
				if contracts.DecodeJSON(report, &value) == nil {
					t.Log("actual run diagnostic", value.Run.Verdict, value.Attempts)
					logTracePreparationDiagnostics(t, h, workspace, value.Attempts)
				}
			}
		}
	})
	first := waitActualDebugCheckpoint(t, h, workspace, run.RunID)
	runningCapture := assertTraceNativeCapture(t, h, capture, workspace, run.RunID, first.AttemptID, "running")
	rpcValue[contracts.DebugCheckpointReply](t, h.cli, "debug.resume", workspace, map[string]any{"runId": run.RunID, "attemptId": first.AttemptID, "checkpointId": first.CheckpointID, "mode": "step"})
	second := waitActualDebugCheckpoint(t, h, workspace, run.RunID)
	if first.CheckpointID == second.CheckpointID {
		t.Fatal("Worker did not create a second actual checkpoint")
	}
	rpcValue[contracts.DebugCheckpointReply](t, h.cli, "debug.resume", workspace, map[string]any{"runId": run.RunID, "attemptId": second.AttemptID, "checkpointId": second.CheckpointID, "mode": "continue"})
	finished := h.waitRun(t, workspace, run.RunID)
	if finished.Verdict.ExitCode != 0 || hits.Load() != 1 {
		report := rpcValue[contracts.RunReport](t, h.cli, "report.get", workspace, map[string]any{"runId": run.RunID})
		t.Fatal("actual producer chain did not complete", finished, report.Attempts, hits.Load())
	}
	closedCapture := assertTraceNativeCapture(t, h, capture, workspace, run.RunID, first.AttemptID, "closed")
	if closedCapture.CaptureID != runningCapture.CaptureID || closedCapture.EventAfter != "3" {
		t.Fatal("native capture identity or final journal changed", runningCapture, closedCapture)
	}
	seen, inputIDs, kinds := map[string]bool{}, map[string]bool{}, map[string]int{}
	after, inputAfter := "", ""
	var last int64
	for {
		page := rpcValue[contracts.RunTracePage](t, h.cli, "run.trace", workspace, map[string]any{"runId": run.RunID, "after": after, "inputAfter": inputAfter, "limit": 2})
		if err := contracts.Validate("RunTracePage", page); err != nil {
			t.Fatal("timeline violated its public contract", err, page)
		}
		high, err := strconv.ParseInt(page.AsOf, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range page.Entries {
			if inputIDs[entry.Input.InputID] || entry.Input.OwnerID != run.RunID || entry.Input.AttemptID != "" && entry.Input.AttemptID != first.AttemptID {
				t.Fatal("input cursor mixed or repeated current facts", entry)
			}
			inputIDs[entry.Input.InputID] = true
			inputAfter = entry.Input.InputID
		}
		for _, event := range page.Events {
			sequence, err := strconv.ParseInt(event.Seq, 10, 64)
			if err != nil || sequence <= last || sequence > high || seen[event.Seq] || event.WorkspaceID != workspace || event.SubjectID == session.SessionID {
				t.Fatal("timeline leaked a borrowed session or lost original order", event)
			}
			var kind, subject, at string
			var data json.RawMessage
			if err := h.db.DB.QueryRow("SELECT kind,subject,body,at FROM events WHERE seq=?", sequence).Scan(&kind, &subject, &data, &at); err != nil || kind != event.Kind || subject != event.SubjectID || at != event.At {
				t.Fatal("timeline fabricated an event", event, err)
			}
			var original any
			if err := contracts.DecodeJSON(data, &original); err != nil {
				t.Fatal(err)
			}
			originalJSON, _ := json.Marshal(original)
			actualJSON, _ := json.Marshal(event.Data)
			if string(originalJSON) != string(actualJSON) {
				t.Fatal("timeline enriched original event data", event, string(data))
			}
			last, seen[event.Seq] = sequence, true
			kinds[event.Kind]++
		}
		if page.Next == "" {
			break
		}
		after = page.Next
	}
	for _, kind := range []string{"run.queued", "run.start", "run.sealed", "hold.acquired", "hold.released", "input.updated", "input.dispatching", "input.settled", "worker.context_planned", "worker.context_retired", "flow.updated", "network.endpoint_planned", "network.endpoint_delivered", "network.endpoint_closed", "network.route_updated", "debug.paused", "debug.resumed"} {
		if kinds[kind] == 0 {
			t.Fatal("actual produced fact missing from timeline", kind, kinds)
		}
	}
	if kinds["debug.paused"] != 2 || kinds["debug.resumed"] != 2 || len(inputIDs) == 0 {
		t.Fatal("overwritten checkpoint or current inputs disappeared", kinds, inputIDs)
	}
	result, transcript := debugToolResult(t, h, workspace, "run.trace", map[string]any{"runId": run.RunID, "attemptId": first.AttemptID, "limit": 2})
	if result["isError"] == true {
		t.Fatal(transcript)
	}
	var page contracts.RunTracePage
	text := result["content"].([]any)[0].(map[string]any)["text"].(string)
	if err := contracts.DecodeJSON([]byte(text), &page); err != nil || len(page.Events) == 0 || page.AttemptID != first.AttemptID {
		t.Fatal("stdio lost the actual timeline", transcript, err)
	}
	if _, err := h.cli.Call(context.Background(), "run.trace", "foreign-workspace", map[string]any{"runId": run.RunID}); err == nil {
		t.Fatal("run trace crossed workspace")
	}
}
