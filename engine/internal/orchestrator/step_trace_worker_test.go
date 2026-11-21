package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
)

const stepTraceWorkerSource = `
import {test,expect} from '@vilox/test';
test('returned calls',{requires:{shown:'ui'},timeoutMs:20000},async c=>{
 await c.ui.getByTestId('username').type('private-author-input');
 await c.testInfo.attach('original attachment',{contentType:'text/plain',body:'private-author-attachment'});
 await expect(c.ui.getByTestId('login'),'shown').toHaveText('登录');
});
test('assertion failure is not RPC failure',{requires:{different:'value'},timeoutMs:20000},async c=>{
 await expect('private-actual-value','different').toEqual('private-expected-value');
});
test('cancel admitted read',{requires:{},network:{scope:'capture'},timeoutMs:20000},async c=>{
 await c.net.request({path:'/private-cancel-wait'}).wait({timeoutMs:15000});
});
test('operation error',{requires:{},timeoutMs:20000},async c=>{
 await c.backend.get('/private-unconfigured-origin');
});
`

// A real installed Node Worker collects the TypeScript, receives an attempt
// credential and calls the real Op handler over its Unix HTTP transport. The
// device is explicitly the isolated provider, not platform/device acceptance.
func TestStepTraceRealWorkerPersistsBeforeSealWithOriginalFailureAndCancellation(t *testing.T) {
	base, run, hold, session := workerNetworkFixture(t)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("actual Node Worker required", err)
	}
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bootstrap); err != nil {
		t.Fatal("build matching Worker before this test", err)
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
	definition, err := workers.CollectSource(t.Context(), "w", root, stepTraceWorkerSource, map[string]any{
		"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}},
		"mockScopes":        map[string]any{"capture": []any{map[string]any{"id": "baseline", "action": "mock", "status": 200, "body": "original"}}},
	})
	if err != nil || len(definition.Manifest) != 4 {
		t.Fatal("real TypeScript collection", definition.Manifest, err)
	}
	run.DefinitionHash = definition.DefinitionHash
	if err := o.Store.Put(t.Context(), "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	socketRoot, err := os.MkdirTemp("", "vl-step-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketRoot) })
	workers.Socket = filepath.Join(socketRoot, "rpc.sock")
	listener, err := net.Listen("unix", workers.Socket)
	if err != nil {
		t.Fatal(err)
	}
	var callsMu sync.Mutex
	calls := map[string][]string{}
	cancelRead := make(chan string, 1)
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
			callsMu.Lock()
			calls[request.Params.AttemptID] = append(calls[request.Params.AttemptID], request.Params.Operation)
			callsMu.Unlock()
			if request.Params.Operation == "net.request" {
				cancelRead <- request.Params.AttemptID
			}
			result, err = o.Op(r.Context(), principal, request.WorkspaceID, request.Params.AttemptID, request.Params.Operation, request.Params.Params)
		}
		if err != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": err.Error(), "data": nil}})
		} else {
			_ = json.NewEncoder(w).Encode(map[string]any{"result": result})
		}
	})}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		if err := <-served; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	device, err := o.Authority.Device(t.Context(), hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	assignment := runCellForTest(t, run, device.DeviceID)
	first := runAttemptForTest(t, o, t.Context(), run, definition, definition.Manifest[0], device, hold, attemptNetwork{}, 0, "", "", assignment)
	if first.Lifecycle != "completed" || first.SealedAt == "" || len(first.Inputs) != 1 || len(first.Attachments) != 1 || first.Checks[0].Status != "pass" {
		t.Fatal("actual successful Worker attempt", first)
	}
	failed := runAttemptForTest(t, o, t.Context(), run, definition, definition.Manifest[1], device, hold, attemptNetwork{}, 1, first.AttemptID, "", assignment)
	if failed.Lifecycle != "completed" || failed.Verdict.Headline != "fail" || failed.Checks[0].Status != "fail" {
		t.Fatal("trace changed actual author assertion failure", failed)
	}
	cancelCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan contracts.Attempt, 1)
	go func() {
		done <- runAttemptForTest(t, o, cancelCtx, run, definition, definition.Manifest[2], device, hold, attemptNetwork{sessionID: session.SessionID}, 2, failed.AttemptID, "", assignment)
	}()
	var cancellingID string
	select {
	case cancellingID = <-cancelRead:
	case result := <-done:
		logManagedPreparationFailure(t, o, result)
		t.Fatal("Worker returned before the read", result)
	case <-time.After(10 * time.Second):
		t.Fatal("Worker read was not sent")
	}
	// The actual handler, not the HTTP fixture, owns admission. Wait for that
	// fact before cancelling so this exercises a terminal cancelled operation.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if value, exists := o.stepTraces.Load(cancellingID); exists {
			trace := value.(*attemptStepTrace)
			trace.mu.Lock()
			admitted := trace.expected > 0
			trace.mu.Unlock()
			if admitted {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("real Op did not admit read")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	var cancelled contracts.Attempt
	select {
	case cancelled = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled Worker did not retire")
	}
	if cancelled.Lifecycle != "cancelled" || cancelled.SealedAt == "" {
		t.Fatal(cancelled)
	}
	assertManagedNetworkCaptureClosed(t, o, cancelled)
	errored := runAttemptForTest(t, o, t.Context(), run, definition, definition.Manifest[3], device, hold, attemptNetwork{}, 3, cancelled.AttemptID, "", assignment)
	if errored.Lifecycle != "author_error" || errored.SealedAt == "" {
		t.Fatal("operation failure was converted to success", errored)
	}
	for _, attempt := range []contracts.Attempt{first, failed, cancelled, errored} {
		steps := recordedSteps(t, o, attempt.AttemptID)
		callsMu.Lock()
		operations := append([]string(nil), calls[attempt.AttemptID]...)
		callsMu.Unlock()
		if len(steps) != len(operations) || len(steps) == 0 || !attempt.EvidenceComplete {
			t.Fatal("actual admitted calls missing at seal", operations, steps, attempt)
		}
		events, err := o.Store.Events(t.Context(), 0, "w", 10000)
		if err != nil {
			t.Fatal(err)
		}
		var sealedSeq int64
		for _, event := range events {
			if event.Kind == "attempt.sealed" && event.SubjectID == attempt.AttemptID {
				sealedSeq, _ = strconv.ParseInt(event.Seq, 10, 64)
			}
		}
		ordinals := map[int64]bool{}
		for _, step := range steps {
			fact := step.fact
			if fact.RunID != run.RunID || fact.DeviceID != hold.DeviceID || fact.StepID == "" || fact.Ordinal < 1 || fact.Ordinal > int64(len(steps)) || ordinals[fact.Ordinal] || step.seq >= sealedSeq {
				t.Fatal("terminal fact scope/order differs from actual Worker", step, sealedSeq)
			}
			ordinals[fact.Ordinal] = true
			if fact.Operation != operations[fact.Ordinal-1] {
				t.Fatal("author admission ordinal mismatch", fact, operations)
			}
			if strings.Contains(string(evidenceJSON(fact)), "private-") {
				t.Fatal("author params leaked into public terminal metadata", fact)
			}
			if fact.Operation == "native.action" && (!contains(fact.InputRefs, first.Inputs[0].InputID) || fact.Status != "returned") {
				t.Fatal("real input reference missing", fact)
			}
			if fact.Operation == "artifact.attach" && !contains(fact.EvidenceRefs, first.Attachments[0].EvidenceID) {
				t.Fatal("real attachment reference missing", fact)
			}
			if (fact.Operation == "check.ui" || fact.Operation == "check.value") && (fact.Status != "returned" || len(fact.EvidenceRefs) == 0) {
				t.Fatal("business assertion relabelled RPC result", fact)
			}
			if fact.Operation == "net.request" && fact.Status != "cancelled" {
				t.Fatal("real admitted cancellation lost", fact)
			}
			if fact.Operation == "backend" && (fact.Status != "error" || fact.ErrorCode != "BACKEND_ORIGIN_REQUIRED") {
				t.Fatal("real author operation error lost", fact)
			}
		}
		if _, exists := o.stepTraces.Load(attempt.AttemptID); exists {
			t.Fatal("sealed Worker retained receipts")
		}
	}
}
