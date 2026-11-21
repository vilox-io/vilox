package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/workersup"
)

const recordingWorkerTransport = `
import http from 'node:http';
import {test} from '@vilox/test';
function must(value:unknown,message:string):asserts value {if(!value)throw Error(message)}
async function send(ctx:any,target:string) {
 const endpoint=await ctx.net.proxy();
 must(endpoint.sourceStrength==='route-only','host fixture claimed App identity');
 const proxy=new URL('http://'+endpoint.proxyAddress);
 return new Promise<{status:number,body:string}>((resolve,reject)=>{
  const body='original-wire-body';
  const req=http.request({hostname:proxy.hostname,port:proxy.port,path:target,method:'POST',agent:false,signal:ctx.signal,headers:{host:new URL(target).host,'content-type':'application/octet-stream','content-length':Buffer.byteLength(body)}},response=>{
   const parts:Buffer[]=[];response.on('data',part=>parts.push(part));response.on('error',reject);response.on('end',()=>resolve({status:response.statusCode!,body:Buffer.concat(parts).toString()}));
  });req.on('error',reject);req.end(body);
 });
}
`

func TestWorkerRecordingAndFrozenReplayUseActualProxy(t *testing.T) {
	base, run, hold, session := workerNetworkFixture(t)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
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
	if err := o.Store.Put(t.Context(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Root: root, Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	socketRoot, err := os.MkdirTemp("", "vl-record-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(socketRoot); err != nil {
			t.Error(err)
		}
	})
	workers.Socket = filepath.Join(socketRoot, "rpc.sock")
	listener, err := net.Listen("unix", workers.Socket)
	if err != nil {
		t.Fatal(err)
	}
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
		if err == nil && (request.Method != "attempt.op" || request.WorkspaceID != "w") {
			err = errors.New("UNEXPECTED_WORKER_RPC")
		}
		var result any
		if err == nil {
			result, err = o.Op(r.Context(), principal, request.WorkspaceID, request.Params.AttemptID, request.Params.Operation, request.Params.Params)
		}
		if err != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": err.Error(), "data": nil}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": result})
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
	var hits atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		hit := hits.Add(1)
		wantHeader := "workspace-frozen"
		if hit == 4 {
			wantHeader = ""
		}
		if r.Header.Get("X-Environment") != wantHeader {
			t.Error("author environment presence or frozen source changed", hit, r.Header.Values("X-Environment"))
		}
		_, _ = fmt.Fprintf(w, "%d:%s", hit, body)
	}))
	defer origin.Close()
	originURL, err := url.Parse(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	target := "http://recording.fixture:" + originURL.Port() + "/capture?duplicate=one&duplicate=two"
	config := map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}, "networkEnvironment": contracts.NetworkEnvironment{HostsOverrides: map[string]string{"recording.fixture": "127.0.0.1"}, RequestHeaderOverrides: map[string][]string{"X-Environment": {"workspace-frozen"}}}}, "mockScopes": map[string]any{"capture": []any{}}}
	runAuthor := func(source string, beforeRun func(workersup.Definition)) contracts.Attempt {
		t.Helper()
		definition, err := workers.CollectSource(t.Context(), "w", root, recordingWorkerTransport+source, config)
		if err != nil {
			t.Fatal(err)
		}
		if len(definition.Manifest) != 1 {
			t.Fatal(definition.Manifest)
		}
		if beforeRun != nil {
			beforeRun(definition)
		}
		if _, err := o.Store.GetInWorkspace(t.Context(), "run", run.RunID, "w", &run); err != nil {
			t.Fatal(err)
		}
		run.DefinitionHash = definition.DefinitionHash
		if err := o.Store.Put(t.Context(), "run", run.RunID, "w", run); err != nil {
			t.Fatal(err)
		}
		device, err := o.Authority.Device(t.Context(), hold.DeviceID)
		if err != nil {
			t.Fatal(err)
		}
		attempt := runAttemptForTest(t, o, t.Context(), run, definition, definition.Manifest[0], device, hold, attemptNetwork{sessionID: session.SessionID}, 0, "", "", runCellForTest(t, run, device.DeviceID))
		if attempt.Lifecycle != "completed" || attempt.SealedAt == "" {
			logManagedPreparationFailure(t, o, attempt)
			t.Fatalf("real author failed: %+v", attempt)
		}
		assertManagedNetworkCaptureClosed(t, o, attempt)
		return attempt
	}
	first := runAuthor(`test('record real wire',{requires:{},network:{scope:'capture'},timeoutMs:20000},async(ctx)=>{
 const recording=await ctx.net.record({match:{path:'/capture'}});
 const first=await send(ctx,`+strconv.Quote(target)+`),second=await send(ctx,`+strconv.Quote(target)+`);
 must(first.body==='1:original-wire-body'&&second.body==='2:original-wire-body','real upstream responses changed');
 const stopped=await recording.stop();
 must(stopped.state==='complete'&&stopped.count===2&&!!stopped.archiveHash,'recording has no complete archive receipt');
 const observed=await ctx.net.observe({match:{path:'/capture'},timeoutMs:0});
 must(observed.complete&&observed.pendingFlowIds.length===0&&observed.resolvedFlowIds.length===2&&observed.requests.length===2,'complete original body range was not observed');
 for(const request of observed.requests){must(request.flow.requestComplete&&request.bodyBase64===Buffer.from('original-wire-body').toString('base64')&&request.evidenceRefs.length>=2,'observation has no actual original body evidence');must(request.flow.appIdentity!=='verified','host traffic claimed target-App identity')}
 const idle=await ctx.net.observe({match:{path:'/capture'},afterSeq:observed.afterSeq,timeoutMs:0});
 must(idle.requests.length===0&&idle.pendingFlowIds.length===0&&idle.resolvedFlowIds.length===0,'cursor rescanned completed flow history');
 const independent=await ctx.net.observe({match:{path:'/capture'},timeoutMs:0});
 must(independent.requests.length===2,'a parallel consumer swallowed the first consumer events');
 await ctx.testInfo.attach('recording',{contentType:'application/json',body:JSON.stringify(stopped)});
 await ctx.net.record(); // Attempt close must cancel, without waiting for explicit stop.
});`, func(definition workersup.Definition) {
		// The definition has already frozen its environment. A later workspace
		// edit must not change the actual dispatch or its forwarded headers.
		var workspace contracts.Workspace
		if _, err := o.Store.GetInWorkspace(t.Context(), "workspace", "w", "w", &workspace); err != nil {
			t.Fatal(err)
		}
		workspace.NetworkEnvironment = &contracts.NetworkEnvironment{RequestHeaderOverrides: map[string][]string{"X-Environment": {"live-after-collection"}}}
		if err := o.Store.Put(t.Context(), "workspace", "w", "w", workspace); err != nil {
			t.Fatal(err)
		}
	})
	var receipt contracts.NetworkRecording
	for _, attachment := range first.Attachments {
		if attachment.Name == "recording" {
			raw, _, release, err := o.Evidence.ReadOwned(t.Context(), attachment.EvidenceID, "w")
			if err != nil {
				t.Fatal(err)
			}
			err = contracts.DecodeJSON(raw, &receipt)
			release()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if receipt.ArchiveEvidenceID == "" {
		t.Fatal("recording receipt missing", first.Attachments)
	}
	raw, _, release, err := o.Evidence.ReadOwned(t.Context(), receipt.ArchiveEvidenceID, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if digest.Hash(raw) != receipt.ArchiveHash {
		t.Fatal("archive hash does not match actual bytes")
	}
	assetPath := filepath.Join(root, "fixtures", "recording.json")
	if err := os.MkdirAll(filepath.Dir(assetPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(assetPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := o.Store.List(t.Context(), "network_recording", "w")
	if err != nil {
		t.Fatal(err)
	}
	cancelled := 0
	for _, raw := range rows {
		var recording struct{ AttemptID, State string }
		if err := json.Unmarshal(raw, &recording); err != nil {
			t.Fatal(err)
		}
		if recording.AttemptID == first.AttemptID && recording.State == "cancelled" {
			cancelled++
		}
	}
	if cancelled != 1 {
		t.Fatal("author teardown completed or leaked an unstopped recording", cancelled)
	}
	second := runAuthor(`test('replay frozen wire',{requires:{},network:{scope:'capture'},timeoutMs:20000},async(ctx)=>{
 const replay=await ctx.net.replay('fixtures/recording.json');
 for(const expected of ['1:original-wire-body','2:original-wire-body']){const response=await send(ctx,`+strconv.Quote(target)+`);must(response.status===200&&response.body===expected,'frozen replay sequence changed')}
 const exhausted=await send(ctx,`+strconv.Quote(target)+`);must(exhausted.status===503,'exhausted sequence escaped');
 const unknown=await send(ctx,`+strconv.Quote(target+"&unknown=1")+`);must(unknown.status===502,'unrecorded URL escaped');
 await replay.stop();
 const actual=await send(ctx,`+strconv.Quote(target)+`);must(actual.body==='3:original-wire-body','stop did not restore real forwarding');
 await ctx.net.replay('fixtures/recording.json'); // TestContext removes this rule handle.
});`, func(definition workersup.Definition) {
		if err := os.WriteFile(assetPath, []byte("modified after frozen collection"), 0600); err != nil {
			t.Fatal(err)
		}
	})
	if hits.Load() != 3 {
		t.Fatal("replay performed real upstream traffic", hits.Load())
	}
	assertWorkerNetworkClosed(t, o, second, true)
	third := runAuthor(`test('later attempt',{requires:{},network:{scope:'capture',environment:{}},timeoutMs:20000},async(ctx)=>{const actual=await send(ctx,`+strconv.Quote(origin.URL+"/capture?duplicate=one&duplicate=two")+`);must(actual.body==='4:original-wire-body','prior replay or environment leaked')});`, nil)
	if hits.Load() != 4 {
		t.Fatal(hits.Load())
	}
	assertWorkerNetworkClosed(t, o, third, false)
	flows, err := o.Net.BindingFlows(t.Context(), "w", first.BindingID)
	if err != nil {
		t.Fatal(err)
	}
	if len(flows) != 2 {
		t.Fatal("recording used invented flow facts", flows)
	}
	for _, flow := range flows {
		if flow.URL != target || flow.RequestHash != digest.Hash([]byte("original-wire-body")) || flow.RequestBodyRef == "" || flow.DeliveredResponseBodyRef == "" || flow.ExchangeRef == "" || flow.RequestHeaders["X-Environment"] != "" || flow.ForwardedRequestHeaders["X-Environment"] != "workspace-frozen" {
			t.Fatal(flow)
		}
	}
}
