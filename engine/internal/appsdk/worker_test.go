package appsdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

func TestActualWorkerSDKOperationUsesBoundAttemptAndReapsEachSession(t *testing.T) {
	f := sdkSetup(t, "socket")
	ctx := context.Background()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
	}
	workers := &workersup.Supervisor{Store: f.db, Node: node, Bootstrap: bootstrap}
	t.Cleanup(func() {
		if err := workers.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	root := t.TempDir()
	var ws contracts.Workspace
	if _, err = f.db.Get(ctx, "workspace", "w", &ws); err != nil {
		t.Fatal(err)
	}
	ws.Root = root
	if err = f.db.Put(ctx, "workspace", "w", "w", ws); err != nil {
		t.Fatal(err)
	}
	source := `import {test} from '@vilox/test';
const plugin={pluginId:'fixture-sdk',pluginVersion:'1.0.0',bridgeId:'app-sdk'};
test('actual SDK operation',{requires:{}},async(ctx)=>{
 const session=await ctx.app.sdk.connect(plugin);
 if(session.deviceId!==ctx.deviceId||session.identity.deviceId!=='opaque-sdk-identity')throw new Error('SDK_SCOPE_NOT_BOUND');
 const first=await ctx.app.sdk.call({...plugin,tool:'read',params:{value:'原值🙂'}});
 if(first.effect!=='read'||first.result.value!=='原值🙂'||first.input)throw new Error('SDK_READ_NOT_EXACT');
 const changed=await ctx.app.sdk.call({...plugin,tool:'write',params:{value:'写入🙂'}});
 if(changed.effect!=='write'||changed.input.certaintyMode!=='app_sdk'||changed.input.settlement!=='settled_ok')throw new Error('SDK_WRITE_NOT_SETTLED');
});`
	definition, err := workers.CollectSource(ctx, "w", root, source, map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}}})
	if err != nil {
		t.Fatal("actual CollectSource", err)
	}
	run := contracts.Run{RunID: "sdk-worker-run", WorkspaceID: "w", Kind: "regression", Lifecycle: "running", DefinitionHash: definition.DefinitionHash, DeviceIDs: []string{f.h.DeviceID}}
	f.h.OwnerKind, f.h.OwnerID = "run", run.RunID
	if err = f.db.Batch(ctx, []store.Doc{{Kind: "hold", ID: f.h.HoldID, Workspace: "w", Value: f.h}, {Kind: "run", ID: run.RunID, Workspace: "w", Value: run}}, "test.sdk-worker", run.RunID, nil); err != nil {
		t.Fatal(err)
	}
	auth := authz.New(f.db)
	o := orchestrator.New(f.db, f.a, auth, f.a.Evidence, nil, workers)
	o.SDK = f.m
	dir, err := os.MkdirTemp("", "vlsdk-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	workers.Socket = filepath.Join(dir, "engine.sock")
	listener, err := net.Listen("unix", workers.Socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, err := auth.Authenticate(r.Context(), r.Header.Get("Authorization"))
		var q struct {
			Method, WorkspaceID string
			Params              struct {
				AttemptID, Operation string
				Params               map[string]any
			}
		}
		decoder := json.NewDecoder(r.Body)
		decoder.UseNumber()
		if err == nil {
			err = decoder.Decode(&q)
		}
		if err == nil && (q.Method != "attempt.op" || q.WorkspaceID != "w") {
			err = errors.New("SDK_WORKER_REQUEST_INVALID")
		}
		var result any
		if err == nil {
			result, err = o.Op(r.Context(), principal, "w", q.Params.AttemptID, q.Params.Operation, q.Params.Params)
		}
		if err != nil {
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": err.Error(), "data": nil}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"result": result})
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Close()
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("sdk-worker-attempt-%d", i)
		a := contracts.Attempt{AttemptID: id, RunID: run.RunID, TestID: definition.Manifest[0].TestID, DeviceID: f.h.DeviceID, HoldID: f.h.HoldID, EpochAtStart: f.h.Epoch, SessionIDAtStart: f.h.SessionID, Lifecycle: "running", DefinitionHash: definition.DefinitionHash}
		if err = f.db.Put(ctx, "attempt", id, "w", a); err != nil {
			t.Fatal(err)
		}
		token, err := auth.Attempt(ctx, id, "w")
		if err != nil {
			t.Fatal(err)
		}
		result, err := workers.ExecuteAttempt(ctx, definition, a.TestID, id, a.DeviceID, token, 10*time.Second)
		if err != nil {
			t.Fatal(result, err)
		}
		if result["status"] != "completed" {
			t.Fatal("actual SDK author failed", result)
		}
		if err = f.m.CloseAttempt(ctx, "w", id); err != nil {
			t.Fatal(err)
		}
		rows, err := f.db.List(ctx, "closure", "w")
		if err != nil {
			t.Fatal(err)
		}
		kinds := map[string]bool{}
		for _, raw := range rows {
			var c contracts.ResourceClosure
			json.Unmarshal(raw, &c)
			if c.OwnerScope == "attempt" && c.OwnerID == id {
				kinds[c.Kind] = true
				if c.Status != "closed" || c.ProofRef == "" {
					t.Fatal("attempt source remains live", c)
				}
			}
		}
		for _, kind := range []string{"worker_context", "app_sdk_session", "device_stream"} {
			if !kinds[kind] {
				t.Fatal("missing real source closure", kind, kinds)
			}
		}
		a.SealedAt = store.Now()
		if err = f.db.Put(ctx, "attempt", id, "w", a); err != nil {
			t.Fatal(err)
		}
		// This is the original real Worker/bridge/Authority chain, projected
		// from its durable events rather than reconstructed from settled input.
		value, _, traceErr := f.db.Snapshot(ctx, func(ctx context.Context) (any, error) {
			high, err := f.db.Seq(ctx)
			if err != nil {
				return nil, err
			}
			events, more, err := f.db.TraceEventPage(ctx, "w", run.RunID, id, "", high, 100)
			if more {
				return nil, errors.New("SDK_TRACE_FIXTURE_PAGE_OVERFLOW")
			}
			return events, err
		})
		if traceErr != nil {
			t.Fatal(traceErr)
		}
		traceKinds, inputIDs := map[string]int{}, map[string]bool{}
		for _, event := range value.([]contracts.Event) {
			traceKinds[event.Kind]++
			if event.Kind == "input.updated" || event.Kind == "input.dispatching" || event.Kind == "input.settled" {
				var input contracts.NativeInput
				if _, err := f.db.GetInWorkspace(ctx, "input", event.SubjectID, "w", &input); err != nil || input.AttemptID != id || input.OwnerID != run.RunID || input.Operation != "app_sdk" {
					t.Fatal("SDK trace crossed the original attempt input", event, input, err)
				}
				inputIDs[input.InputID] = true
				if stringMust, _ := json.Marshal(event.Data); string(stringMust) != "{}" {
					t.Fatal("SDK trace invented historical settlement data", event)
				}
			}
		}
		if len(inputIDs) != 1 || traceKinds["input.updated"] != 1 || traceKinds["input.dispatching"] != 1 || traceKinds["input.settled"] != 1 || traceKinds["app_sdk.updated"] < 2 || traceKinds["worker.context_planned"] != 1 || traceKinds["worker.context_retired"] != 1 {
			t.Fatal("real SDK lifecycle absent from trace", inputIDs, traceKinds)
		}
	}
	if f.calls.Load() != 4 || f.carrier.opens.Load() != 2 {
		t.Fatal("SDK session crossed attempt ownership", f.calls.Load(), f.carrier.opens.Load())
	}
}
