package orchestrator

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/workersup"
)

// This is authored TypeScript collected and executed by the installed Worker.
// Its HTTP bytes go to the current net.proxy() address, never Host backend I/O.
// No Flow, network assertion, or worker completion is supplied by the fixture.
const workerNetworkAuthor = `
import http from 'node:http';
import {test,expect} from '@vilox/test';
function must(value:unknown,message:string):asserts value { if(!value)throw Error(message); }
async function post(ctx:any,path:string,body:string) {
 const endpoint=await ctx.net.proxy();
 must(endpoint.sourceStrength==='route-only','proxy endpoint promoted fixture App identity');
 const proxy=new URL('http://'+endpoint.proxyAddress);
 return new Promise<string>((resolve,reject)=>{
  const req=http.request({hostname:proxy.hostname,port:proxy.port,path:'http://fixture.invalid'+path,method:'POST',agent:false,signal:ctx.signal,
   headers:{host:'fixture.invalid','content-type':'application/json','content-length':Buffer.byteLength(body),'x-fixture':'author-original'}},response=>{
    const chunks:Buffer[]=[];
    response.on('data',chunk=>chunks.push(chunk));response.on('error',reject);
    response.on('end',()=>{if(response.statusCode!==200)reject(Error('proxy response '+response.statusCode));else resolve(Buffer.concat(chunks).toString())});
   });
  req.on('error',reject);req.end(body);
 });
}
test('worker network body and handles',{
 requires:{hit:'network',absent:'network',strong:{source:'network',sourceStrength:'target-app',required:false}},
 network:{scope:'capture'},timeoutMs:20000
},async(ctx)=>{
 const id=ctx.net.uniqueId();
 const match={path:'/profile',method:'POST',query:{id},headers:{'X-Fixture':'author-original'},body:{fields:{'/event':'click','/number':42}}};
 const mock=await ctx.net.mock([{id:'dynamic-profile',path:'/profile',method:'POST',requestBody:{fields:{'/event':'click'}},action:'mock',status:200,body:'dynamic-profile'}]);
 const recording=await ctx.net.record();
 const observed=ctx.net.request(match,'hit');
 const waiting=observed.wait({timeoutMs:5000});
 const original='{ "event":"click", "number":42, "extra":null }';
 must(await post(ctx,'/profile?id='+id,original)==='dynamic-profile','dynamic mock did not serve actual upload');
 const facts=await waiting;
 must(facts.count===1&&facts.complete,'event wait did not return complete original request');
 const closed=await recording.stop();
 const check=await expect(observed).toHaveBeenCalledWith({body:{fields:{'/event':'click','/number':42}}},{recordingId:closed.recordingId,times:1});
 must(check.status==='pass'&&check.source==='network'&&check.sourceStrength==='route-only','network check lost real provenance');
 const captured=await ctx.net.capture(match,{timeoutMs:0,decode:{format:'json'}});
 must(captured.bodyBase64===Buffer.from(original).toString('base64'),'capture changed original bytes');
 must(captured.decoded.event==='click'&&captured.decoded.number===42&&captured.decoded.extra===null,'capture lost JSON fields');
 must(captured.flow.requestComplete&&captured.evidenceRefs.length===2,'capture lacks producer evidence');
 must(captured.flow.ruleRevision===mock.ruleRevision&&captured.flow.ruleSnapshotId===mock.version&&captured.flow.rulesHash===mock.rulesHash,'capture lost admitted rule version');
 const absent=await expect(ctx.net.request({path:'/absent'},'absent')).toHaveBeenCalled({recordingId:closed.recordingId,times:0});
 must(absent.status==='pass'&&absent.sourceStrength==='route-only','exact-zero assertion lost current scope');
 const strong=await expect(ctx.net.request(match,'strong')).toHaveBeenCalled({recordingId:closed.recordingId,times:1});
 must(strong.status==='unverified','fixture traffic claimed target App identity');
 const removed=await mock.stop();
 must(removed.version!==mock.version,'stop did not create a new rule version');
 must(await post(ctx,'/profile?id='+id,original)==='baseline','stopped handle still matched');
 const finalizer=await ctx.net.mock([{id:'finally-rule',path:'/finally',action:'mock',status:200,body:'finally'}]);
 try {
  try { must(await post(ctx,'/finally','{}')==='finally','finally mock missing'); throw Error('expected-author-finally'); }
  finally { await finalizer.stop(); }
 } catch(error) { must(error instanceof Error&&error.message==='expected-author-finally','author finally suppressed the real error'); }
 must(await post(ctx,'/finally','{}')==='baseline','author finally did not remove mock');
 const automatic=await ctx.net.mock([{id:'automatic-rule',path:'/leak',action:'mock',status:200,body:'automatic'}]);
 must(await post(ctx,'/leak','{}')==='automatic','automatic cleanup rule missing');
 await ctx.testInfo.attach('network-roundtrip',{contentType:'application/json',body:JSON.stringify({mock,removed,automatic,captured})});
 // Deliberately leave this handle to TestContext cleanup.
});
test('worker cancelled network scope',{
 requires:{},network:{scope:'capture'},timeoutMs:20000
},async(ctx)=>{
 const mock=await ctx.net.mock([{id:'cancelled-rule',path:'/leak',action:'mock',status:200,body:'cancelled-attempt'}]);
 must(await post(ctx,'/leak','{}')==='cancelled-attempt','cancel mock did not become active');
 await ctx.testInfo.attach('cancel-registration',{contentType:'application/json',body:JSON.stringify(mock)});
 await ctx.net.request({path:'/cancel-barrier'}).wait();
});
test('worker next attempt isolation',{
 requires:{isolated:'network'},network:{scope:'capture'},timeoutMs:20000
},async(ctx)=>{
 const recording=await ctx.net.record();
 must(await post(ctx,'/leak','{}')==='baseline','previous attempt leaked dynamic rules');
 const closed=await recording.stop();
 const check=await expect(ctx.net.request({path:'/leak'},'isolated')).toHaveBeenCalled({recordingId:closed.recordingId,times:1});
 must(check.status==='pass'&&check.sourceStrength==='route-only','next attempt lacks its own proxy evidence');
});
`

type workerNetworkCall struct {
	attempt, operation string
	params             map[string]any
	err                error
}

func TestWorkerNetworkAuthorSDKUsesRealProxyAndAttemptCleanup(t *testing.T) {
	base, run, hold, session := workerNetworkFixture(t)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("actual Node Worker is required", err)
	}
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bootstrap); err != nil {
		t.Fatal("build matching worker before this integration test", err)
	}
	workers := &workersup.Supervisor{Store: base.Store, Node: node, Bootstrap: bootstrap}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := workers.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	o := New(base.Store, base.Authority, authz.New(base.Store), base.Authority.Evidence, base.Net, workers)
	root := t.TempDir()
	workspace := contracts.Workspace{WorkspaceID: "w", Root: root, Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}
	if err := o.Store.Put(t.Context(), "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	definition, err := workers.CollectSource(t.Context(), "w", root, workerNetworkAuthor, map[string]any{
		"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}},
		"mockScopes":        map[string]any{"capture": []any{map[string]any{"id": "baseline", "action": "mock", "status": 200, "body": "baseline"}}},
	})
	if err != nil {
		t.Fatal("real author collection", err)
	}
	if len(definition.Manifest) != 3 {
		t.Fatal("author tests were not collected", definition.Manifest)
	}
	run.DefinitionHash = definition.DefinitionHash
	if err := o.Store.Put(t.Context(), "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	// macOS Unix socket paths must fit sockaddr_un, including the filename.
	socketDir, err := os.MkdirTemp("", "vln-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(socketDir); err != nil {
			t.Error(err)
		}
	})
	socket := filepath.Join(socketDir, "engine.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var lock sync.Mutex
	calls := []workerNetworkCall{}
	cancelReady := make(chan struct{})
	var cancelReadyOnce sync.Once
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, err := o.Auth.Authenticate(r.Context(), r.Header.Get("Authorization"))
		var request struct {
			Method, WorkspaceID string
			Params              struct {
				AttemptID, Operation string
				Params               map[string]any
			}
		}
		decoder := json.NewDecoder(r.Body)
		decoder.UseNumber()
		if err == nil {
			err = decoder.Decode(&request)
		}
		var result any
		if err == nil && (request.Method != "attempt.op" || request.WorkspaceID != "w") {
			err = errors.New("UNEXPECTED_WORKER_RPC")
		}
		if err == nil {
			lock.Lock()
			index := len(calls)
			calls = append(calls, workerNetworkCall{attempt: request.Params.AttemptID, operation: request.Params.Operation, params: request.Params.Params})
			lock.Unlock()
			if request.Params.Operation == "net.request" && object(request.Params.Params, "match")["path"] == "/cancel-barrier" {
				cancelReadyOnce.Do(func() { close(cancelReady) })
			}
			result, err = o.Op(r.Context(), principal, request.WorkspaceID, request.Params.AttemptID, request.Params.Operation, request.Params.Params)
			lock.Lock()
			calls[index].err = err
			lock.Unlock()
		}
		if err != nil {
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": err.Error(), "data": nil}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"result": result})
	})}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-served; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	workers.Socket = socket
	device, err := o.Authority.Device(t.Context(), hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	assignment := runCellForTest(t, run, device.DeviceID)
	first := runAttemptForTest(t, o, t.Context(), run, definition, definition.Manifest[0], device, hold, attemptNetwork{sessionID: session.SessionID}, 0, "", "", assignment)
	if first.Lifecycle != "completed" || first.SealedAt == "" {
		logManagedPreparationFailure(t, o, first)
		t.Fatalf("actual author body failed: %+v", first)
	}
	assertWorkerNetworkCheck(t, first, "hit", "pass", "route-only")
	assertWorkerNetworkCheck(t, first, "absent", "pass", "route-only")
	assertWorkerNetworkCheck(t, first, "strong", "unverified", "route-only")
	for _, check := range first.Checks {
		if check.ObligationID == "absent" {
			assertion := check.Assertion.NetworkRequest
			if assertion.Times == nil || *assertion.Times != 0 || assertion.TimeoutMs == nil || *assertion.TimeoutMs != 0 {
				t.Fatal("exact zero presence was lost", assertion)
			}
		}
	}
	for _, obligation := range first.Obligations {
		if obligation.ObligationID == "strong" && obligation.SourceStrength != "target-app" {
			t.Fatal("strong obligation was weakened instead of truthfully unverified", obligation)
		}
	}
	assertWorkerNetworkClosed(t, o, first, true)

	var attachment contracts.AttemptAttachment
	for _, item := range first.Attachments {
		if item.Name == "network-roundtrip" {
			attachment = item
		}
	}
	if attachment.EvidenceID == "" {
		t.Fatal("author capture result did not survive the real hostcall")
	}
	raw, _, release, err := o.Evidence.ReadOwned(t.Context(), attachment.EvidenceID, "w")
	if err != nil {
		t.Fatal(err)
	}
	var roundtrip struct {
		Mock, Automatic contracts.NetworkMockRegistration
		Removed         contracts.NetworkMockMutation
		Captured        contracts.NetworkCapturedRequest
	}
	err = contracts.DecodeJSON(raw, &roundtrip)
	release()
	if err != nil {
		t.Fatal(err)
	}
	original, err := base64.StdEncoding.DecodeString(roundtrip.Captured.BodyBase64)
	if err != nil || string(original) != `{ "event":"click", "number":42, "extra":null }` {
		t.Fatal("capture transport changed body", string(original), err)
	}
	flows, err := o.Net.BindingFlows(t.Context(), "w", first.BindingID)
	if err != nil {
		t.Fatal(err)
	}
	var real contracts.Flow
	for _, flow := range flows {
		if flow.FlowID == roundtrip.Captured.Flow.FlowID {
			real = flow
		}
	}
	if real.RequestBodyRef == "" || !real.RequestComplete || real.RuleRevision != roundtrip.Mock.RuleRevision || real.RuleSnapshotID != roundtrip.Mock.Version {
		t.Fatal("SDK result lacks actual proxy Flow", real)
	}
	body, _, release, err := o.Evidence.ReadOwned(t.Context(), real.RequestBodyRef, "w")
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(original) {
		t.Error("capture was not the producer's original body")
	}
	release()

	cancelledCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelledResult := make(chan contracts.Attempt, 1)
	go func() {
		cancelledResult <- runAttemptForTest(t, o, cancelledCtx, run, definition, definition.Manifest[1], device, hold, attemptNetwork{sessionID: session.SessionID}, 1, first.AttemptID, "", assignment)
	}()
	select {
	case <-cancelReady:
		cancel()
	case <-time.After(10 * time.Second):
		t.Fatal("real Worker did not start cancellable network wait")
	}
	var cancelled contracts.Attempt
	select {
	case cancelled = <-cancelledResult:
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled Worker context did not retire")
	}
	if cancelled.Lifecycle != "cancelled" || cancelled.SealedAt == "" {
		t.Fatal("cancelled attempt did not seal", cancelled)
	}
	assertWorkerNetworkClosed(t, o, cancelled, true)
	later := runAttemptForTest(t, o, t.Context(), run, definition, definition.Manifest[2], device, hold, attemptNetwork{sessionID: session.SessionID}, 2, cancelled.AttemptID, "", assignment)
	if later.Lifecycle != "completed" {
		t.Fatalf("next actual author attempt failed: %+v", later)
	}
	assertWorkerNetworkCheck(t, later, "isolated", "pass", "route-only")
	assertWorkerNetworkClosed(t, o, later, false)
	laterFlows, err := o.Net.BindingFlows(t.Context(), "w", later.BindingID)
	if err != nil || len(laterFlows) != 1 || laterFlows[0].RuleID != "baseline" || laterFlows[0].BindingID == first.BindingID || laterFlows[0].BindingID == cancelled.BindingID {
		t.Fatal("attempt evidence/rules leaked", laterFlows, err)
	}

	var manual contracts.NetworkSession
	if _, err := o.Store.GetInWorkspace(t.Context(), "network_session", session.SessionID, "w", &manual); err != nil || manual.State != "paused" || manual.BindingID != session.BindingID || manual.Owner.Kind != "run" || manual.Owner.RunID != run.RunID {
		t.Fatal("attempt rules took over the manual listener", manual, err)
	}

	lock.Lock()
	defer lock.Unlock()
	manualStops, automaticStops := 0, 0
	for _, call := range calls {
		if call.attempt != first.AttemptID || call.operation != "net.unmock" || call.err != nil {
			continue
		}
		if call.params["mockId"] == roundtrip.Mock.MockID {
			manualStops++
		}
		if call.params["mockId"] == roundtrip.Automatic.MockID {
			automaticStops++
		}
	}
	if manualStops != 1 || automaticStops != 1 {
		t.Fatal("handle stop or TestContext cleanup did not cross actual Op", manualStops, automaticStops)
	}
	// Omitting timeout must remain omission all the way from Author SDK to Op.
	foundOmitted := false
	for _, call := range calls {
		if call.attempt == cancelled.AttemptID && call.operation == "net.request" {
			_, present := call.params["timeoutMs"]
			foundOmitted = !present
		}
	}
	if !foundOmitted {
		t.Fatal("SDK invented a timeout for the cancelled event wait")
	}
}

func assertWorkerNetworkCheck(t *testing.T, a contracts.Attempt, id, status, strength string) {
	t.Helper()
	for _, check := range a.Checks {
		if check.ObligationID == id {
			if check.Source != "network" || check.Status != status || check.SourceStrength != strength || len(check.EvidenceRefs) == 0 || check.Assertion == nil || check.Assertion.NetworkRequest == nil {
				t.Fatalf("network check %s is not authoritative: %+v", id, check)
			}
			return
		}
	}
	t.Fatal("network obligation not executed", id, a.Checks)
}

func assertWorkerNetworkClosed(t *testing.T, o *Orchestrator, a contracts.Attempt, hasDynamic bool) {
	t.Helper()
	assertManagedNetworkCaptureClosed(t, o, a)
	var binding contracts.Binding
	if _, err := o.Store.GetInWorkspace(t.Context(), "binding", a.BindingID, "w", &binding); err != nil || binding.State != "sealed" || binding.Ready {
		t.Fatal("attempt binding did not close", binding, err)
	}
	if hasDynamic {
		var head struct {
			ClosedAt string `json:"closedAt"`
		}
		if _, err := o.Store.GetInWorkspace(t.Context(), "network_attempt_rule_head", a.BindingID, "w", &head); err != nil || head.ClosedAt == "" {
			t.Fatal("dynamic program still admitted after attempt close", head, err)
		}
	}
	var closure contracts.ResourceClosure
	if _, err := o.Store.GetInWorkspace(t.Context(), "closure", a.AttemptID+":worker", "w", &closure); err != nil || closure.Kind != "worker_context" || closure.Status != "closed" || closure.ProofRef == "" {
		t.Fatal("actual Worker context has no retirement receipt", closure, err)
	}
	endpoints, err := o.Net.RunEndpoints(t.Context(), "w", a.RunID, a.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, endpoint := range endpoints {
		if endpoint.AttemptID == a.AttemptID {
			found = true
			if endpoint.State != "closed" {
				t.Fatal("attempt proxy listener still active", endpoint)
			}
			connection, err := net.DialTimeout("tcp", endpoint.HostAddress, 100*time.Millisecond)
			if err == nil {
				connection.Close()
				t.Fatal("closed attempt proxy still accepts requests")
			}
		}
	}
	if !found {
		t.Fatal("attempt endpoint history disappeared", a.AttemptID)
	}
	// Closure never creates a new authorization to mutate the retired binding.
	if _, err := o.Net.RegisterAttemptMock(t.Context(), "w", a.BindingID, contracts.AttemptNetMockParams{Rules: []contracts.NetworkRule{{ID: "too-late", Action: "mock", Status: 200}}}); err == nil {
		t.Fatal("sealed attempt admitted a new rule")
	}
	if !strings.HasPrefix(closure.ProofRef, "worker-context-retired:") && !strings.HasPrefix(closure.ProofRef, "worker-group-retired:") {
		t.Fatal("unexpected Worker retirement proof", closure.ProofRef)
	}
}

// Only the device and its reverse carrier are fixtures. The binding, traffic,
// event journal, Check evidence, and Worker retirement all use their real owners.
func workerNetworkFixture(t *testing.T) (*Orchestrator, contracts.Run, contracts.Hold, contracts.NetworkSession) {
	t.Helper()
	ctx := t.Context()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	device, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { device.Close() })
	a := authority.New(db, ev, []providers.Provider{device})
	if _, err := a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	plane := netplane.New(db, ev)
	t.Cleanup(func() { plane.Close() })
	o := &Orchestrator{Store: db, Authority: a, Net: plane}
	prepareManagedNetworkCapture(t, o, "fake-device")
	run := contracts.Run{RunID: "worker-network", WorkspaceID: "w", DeviceIDs: []string{"fake-device"}, Lifecycle: "running", Assignments: []contracts.RunCellAssignment{{CellID: "worker-network-cell", DeviceID: "fake-device", State: "pending", AttemptIDs: []string{}}}}
	if err := db.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	hold, err := a.Acquire(ctx, "w", run.DeviceIDs[0], run.RunID, "run")
	if err != nil {
		t.Fatal(err)
	}
	session, err := plane.Open(ctx, netplane.Session{WorkspaceID: "w", DeviceID: hold.DeviceID, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "managed-principal"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{{ID: "manual", Action: "mock", Status: 200, Body: "manual"}}})
	if err != nil {
		t.Fatal(err)
	}
	run.NetworkSessions = map[string]string{hold.DeviceID: session.SessionID}
	if err := db.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	plane.Routes = proxyroute.New(db, map[string]proxyroute.Adapter{"android": workerNetworkCarrier{}}, "fixture", plane.ClaimProxyRoute, plane.VerifyProxyListener)
	client, err := a.Device(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plane.PrepareProxyRoute(ctx, "w", session.SessionID, client, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 18899}); err != nil {
		t.Fatal(err)
	}
	if _, err := plane.Borrow(ctx, "w", session.SessionID, hold.DeviceID, run.RunID); err != nil {
		t.Fatal(err)
	}
	return o, run, hold, session
}

type workerNetworkCarrier struct{}

func (workerNetworkCarrier) PlanProxyRoute(context.Context, contracts.Device, string, int64) (map[string]string, error) {
	return map[string]string{"fixture": "reverse"}, nil
}
func (workerNetworkCarrier) ProxyPorts(context.Context, contracts.Device) (map[int]bool, error) {
	return nil, nil
}
func (workerNetworkCarrier) OpenProxyRoute(_ context.Context, r proxyroute.Route) (string, error) {
	return proxyroute.Proof("fixture-ready", r), nil
}
func (workerNetworkCarrier) CloseProxyRoute(_ context.Context, r proxyroute.Route, _ contracts.Device, beforeDispatch func() error) (string, error) {
	if r.Kind == "reverse" {
		if err := beforeDispatch(); err != nil {
			return "", err
		}
	}
	return proxyroute.Proof("fixture-closed", r), nil
}
func (workerNetworkCarrier) ConfirmProxyRouteAbsent(_ context.Context, r proxyroute.Route) (string, error) {
	return proxyroute.Proof("fixture-absent", r), nil
}
func (workerNetworkCarrier) VerifyProxyRoute(context.Context, proxyroute.Route) error { return nil }
