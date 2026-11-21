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
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

func backendOriginFixture(t *testing.T, origins []string) (*Orchestrator, contracts.Workspace, contracts.Attempt) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	o := &Orchestrator{Store: db, Evidence: ev, Authority: authority.New(db, ev, nil)}
	w := contracts.Workspace{WorkspaceID: "w", BackendOrigins: origins}
	a := contracts.Attempt{AttemptID: "backend-attempt", RunID: "backend-run", Lifecycle: "running", EvidenceComplete: true,
		Checks: []contracts.CheckResult{{ObligationID: "state", Required: true, Source: "backend", SourceStrength: "http-response", Status: "not_run"}}}
	if err := db.Put(t.Context(), "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(t.Context(), "attempt", a.AttemptID, "w", a); err != nil {
		t.Fatal(err)
	}
	return o, w, a
}

func backendOriginServer(t *testing.T, label string, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		json.NewEncoder(w).Encode(map[string]any{"server": label})
	}))
	t.Cleanup(server.Close)
	return server
}

func TestBackendOriginSelectsExactDestinationAndRecordsExecutedOrigin(t *testing.T) {
	var leftCalls, rightCalls atomic.Int32
	left := backendOriginServer(t, "left", &leftCalls)
	right := backendOriginServer(t, "right", &rightCalls)
	o, w, a := backendOriginFixture(t, []string{left.URL, right.URL})
	for _, call := range []struct{ method, origin, want string }{{"GET", right.URL, "right"}, {"POST", left.URL, "left"}, {"DELETE", right.URL, "right"}} {
		result, err := o.backend(t.Context(), w, a, map[string]any{"method": call.method, "path": "/state", "origin": call.origin, "body": map[string]any{"label": call.want}})
		if err != nil || result.(map[string]any)["server"] != call.want {
			t.Fatal("selected origin was not used", result, err)
		}
	}
	check, err := o.checkBackend(t.Context(), w, a, map[string]any{"obligationId": "state", "path": "/state", "origin": right.URL, "expected": map[string]any{"server": "right"}})
	if err != nil || check.Status != "pass" || check.Assertion == nil || check.Assertion.Backend == nil || check.Assertion.Backend.Origin != right.URL {
		t.Fatal("executed backend assertion lost the actual origin", check, err)
	}
	if leftCalls.Load() != 1 || rightCalls.Load() != 3 {
		t.Fatal("request was sent to an unselected origin or replayed", leftCalls.Load(), rightCalls.Load())
	}
	assertBackendOriginReceipts(t, o, []string{right.URL, left.URL, right.URL, right.URL})
}

func TestBackendOriginRejectsAmbiguousOrOutOfScopeInputBeforeDispatch(t *testing.T) {
	var leftCalls, rightCalls atomic.Int32
	left := backendOriginServer(t, "left", &leftCalls)
	right := backendOriginServer(t, "right", &rightCalls)
	o, w, a := backendOriginFixture(t, []string{left.URL, right.URL})
	for _, tc := range []struct {
		name, want string
		origins    []string
		params     map[string]any
	}{
		{"ambiguous", "BACKEND_ORIGIN_REQUIRED", w.BackendOrigins, map[string]any{}},
		{"undeclared", "BACKEND_ORIGIN_REQUIRED", nil, map[string]any{}},
		{"unauthorized", "BACKEND_ORIGIN_NOT_ALLOWED", []string{left.URL}, map[string]any{"origin": right.URL}},
		{"empty", "BACKEND_ORIGIN_INVALID", w.BackendOrigins, map[string]any{"origin": ""}},
		{"null", "BACKEND_ORIGIN_INVALID", w.BackendOrigins, map[string]any{"origin": nil}},
		{"path-suffix", "BACKEND_ORIGIN_INVALID", []string{left.URL + "/qa"}, map[string]any{"origin": left.URL + "/qa"}},
		{"root-slash", "BACKEND_ORIGIN_INVALID", []string{left.URL + "/"}, map[string]any{"origin": left.URL + "/"}},
		{"query", "BACKEND_ORIGIN_INVALID", []string{left.URL + "?token=x"}, map[string]any{"origin": left.URL + "?token=x"}},
		{"empty-query", "BACKEND_ORIGIN_INVALID", []string{left.URL + "?"}, map[string]any{"origin": left.URL + "?"}},
		{"fragment", "BACKEND_ORIGIN_INVALID", []string{left.URL + "#x"}, map[string]any{"origin": left.URL + "#x"}},
		{"empty-fragment", "BACKEND_ORIGIN_INVALID", []string{left.URL + "#"}, map[string]any{"origin": left.URL + "#"}},
		{"credentials", "BACKEND_ORIGIN_INVALID", []string{"http://user:secret@" + left.Listener.Addr().String()}, map[string]any{"origin": "http://user:secret@" + left.Listener.Addr().String()}},
		{"scheme", "BACKEND_ORIGIN_INVALID", []string{"ftp://" + left.Listener.Addr().String()}, map[string]any{"origin": "ftp://" + left.Listener.Addr().String()}},
		{"absolute-path", "BACKEND_PATH_OUT_OF_SCOPE", w.BackendOrigins, map[string]any{"origin": left.URL, "path": right.URL + "/outside"}},
		{"authority-path", "BACKEND_PATH_OUT_OF_SCOPE", w.BackendOrigins, map[string]any{"origin": left.URL, "path": "//" + right.Listener.Addr().String() + "/outside"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frozen := w
			frozen.BackendOrigins = tc.origins
			params := map[string]any{"method": "POST", "path": "/mutation", "body": map[string]any{"effect": true}}
			for key, value := range tc.params {
				params[key] = value
			}
			if _, err := o.backend(t.Context(), frozen, a, params); err == nil || err.Error() != tc.want {
				t.Fatal("invalid selection was not explicitly rejected", err)
			}
		})
	}
	if _, err := o.checkBackend(t.Context(), w, a, map[string]any{"obligationId": "state", "path": "/state", "expected": nil}); err == nil || err.Error() != "BACKEND_ORIGIN_REQUIRED" {
		t.Fatal("check hid origin configuration failure as an observation", err)
	}
	if leftCalls.Load() != 0 || rightCalls.Load() != 0 {
		t.Fatal("invalid request reached an HTTP backend", leftCalls.Load(), rightCalls.Load())
	}
	closures, err := o.Store.List(t.Context(), "closure", "w")
	if err != nil || len(closures) != 0 {
		t.Fatal("invalid origin reached effect planning", closures, err)
	}
}

func TestBackendOriginSingleDefaultAndRedirectNeverChangeAuthority(t *testing.T) {
	var targetCalls atomic.Int32
	target := backendOriginServer(t, "redirect-target", &targetCalls)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/redirect" {
			w.Header().Set("Location", target.URL+"/outside")
			w.WriteHeader(http.StatusFound)
		}
		io.WriteString(w, `{"server":"single"}`)
	}))
	defer server.Close()
	o, w, a := backendOriginFixture(t, []string{server.URL})
	if _, err := o.backend(t.Context(), w, a, map[string]any{"method": "GET", "path": "/redirect"}); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"obligationId": "state", "path": "/state", "expected": map[string]any{"server": "single"}}
	check, err := o.checkBackend(t.Context(), w, a, params)
	if err != nil || check.Status != "pass" || check.Assertion == nil || check.Assertion.Backend == nil || check.Assertion.Backend.Origin != server.URL {
		t.Fatal("single-origin omission lost actual destination", check, err)
	}
	if _, changed := params["origin"]; changed {
		t.Fatal("recording the executed origin mutated the author request")
	}
	if calls.Load() != 2 || targetCalls.Load() != 0 {
		t.Fatal("HTTP redirect changed authority", calls.Load(), targetCalls.Load())
	}
	assertBackendOriginReceipts(t, o, []string{server.URL, server.URL})
}

func TestBackendOriginCancelledOrUnknownEffectDoesNotReplay(t *testing.T) {
	for _, mode := range []string{"cancel", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			var selectedCalls, otherCalls atomic.Int32
			other := backendOriginServer(t, "other", &otherCalls)
			accepted := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				selectedCalls.Add(1)
				io.Copy(io.Discard, r.Body)
				accepted <- struct{}{}
				if mode == "cancel" {
					<-r.Context().Done()
					return
				}
				connection, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				connection.Close()
			}))
			defer server.Close()
			o, w, a := backendOriginFixture(t, []string{other.URL, server.URL})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := o.backend(ctx, w, a, map[string]any{"method": "POST", "path": "/mutation", "origin": server.URL, "body": map[string]any{"created": true}})
				done <- err
			}()
			select {
			case <-accepted:
			case <-time.After(5 * time.Second):
				t.Fatal("selected backend did not receive original request")
			}
			if mode == "cancel" {
				cancel()
			}
			select {
			case err := <-done:
				if err == nil || err.Error() != "BACKEND_UNKNOWN_EFFECT" {
					t.Fatal("unknown mutation was reported as completed", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("local producer did not retire")
			}
			if selectedCalls.Load() != 1 || otherCalls.Load() != 0 {
				t.Fatal("unknown effect was replayed or moved to another origin", selectedCalls.Load(), otherCalls.Load())
			}
			rows, err := o.Store.List(t.Context(), "closure", "w")
			if err != nil || len(rows) != 3 {
				t.Fatal(rows, err)
			}
			for _, raw := range rows {
				var closure contracts.ResourceClosure
				if err := contracts.DecodeJSON(raw, &closure); err != nil {
					t.Fatal(err)
				}
				switch closure.Kind {
				case "backend_effect":
					if closure.Status != "unresolved" || closure.Reason != "unknown_effect" || closure.ProofRef != "" {
						t.Fatal("remote uncertainty lost", closure)
					}
				case "backend_transport":
					if closure.Status != "closed" || !closure.Critical || closure.ProofRef == "" {
						t.Fatal("local producer lacks closure proof", closure)
					}
				case "backend_result":
					if closure.Status != "unresolved" {
						t.Fatal("failed response claimed author delivery", closure)
					}
				default:
					t.Fatal("unexpected producer", closure)
				}
			}
		})
	}
}

func assertBackendOriginReceipts(t *testing.T, o *Orchestrator, want []string) {
	t.Helper()
	events, err := o.Store.Events(t.Context(), 0, "w", 1000)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, event := range events {
		if event.Kind == "backend.receipt" {
			got = append(got, event.Data.(map[string]any)["origin"].(string))
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatal("actual backend receipts lost selected origins", got, want)
	}
}

func TestBackendAuthorSDKTransmitsOriginPresenceAndUsesFrozenAllowlist(t *testing.T) {
	var leftCalls, rightCalls, liveOnlyCalls atomic.Int32
	left := backendOriginServer(t, "left", &leftCalls)
	right := backendOriginServer(t, "right", &rightCalls)
	liveOnly := backendOriginServer(t, "live-only", &liveOnlyCalls)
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
		if err := workers.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	o := New(base.Store, base.Authority, authz.New(base.Store), base.Authority.Evidence, base.Net, workers)
	root := t.TempDir()
	w := contracts.Workspace{WorkspaceID: "w", Root: root, Apps: map[string]string{"android": "dev.vilox.fixture"}, BackendOrigins: []string{left.URL, right.URL, liveOnly.URL}}
	if err := o.Store.Put(t.Context(), "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	source := fmt.Sprintf(`
import {test,expect,OpError} from '@vilox/test';
function must(value:unknown,message:string):asserts value {if(!value)throw Error(message)}
async function rejects(action:()=>Promise<unknown>,code:string){try{await action();throw Error('request was not rejected')}catch(error){must(error instanceof OpError&&error.code===code,'unexpected backend rejection')}}
test('explicit backend origin',{requires:{state:'backend'}},async ctx=>{
 const right=await ctx.backend.get('/state',{origin:%q});must(right.server==='right','GET selected wrong origin');
 const left=await ctx.backend.post('/mutation',{name:'original Ω🙂'},{origin:%q});must(left.server==='left','POST selected wrong origin');
 await ctx.backend.delete('/mutation',{origin:%q});
 await rejects(()=>ctx.backend.get('/ambiguous'),'BACKEND_ORIGIN_REQUIRED');
 await rejects(()=>ctx.backend.get('/live-only',{origin:%q}),'BACKEND_ORIGIN_NOT_ALLOWED');
 await expect.backend('state','/state',{origin:%q}).toEqual({server:'right'});
});`, right.URL, left.URL, right.URL, liveOnly.URL, right.URL)
	definition, err := workers.CollectSource(t.Context(), "w", root, source, map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}, "backendOrigins": []any{left.URL, right.URL}}})
	if err != nil || len(definition.Manifest) != 1 {
		t.Fatal("actual backend author collection", definition, err)
	}
	run.DefinitionHash = definition.DefinitionHash
	if err := o.Store.Put(t.Context(), "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	var lock sync.Mutex
	var calls []workerNetworkCall
	workers.Socket = backendOriginRPC(t, o, func(call workerNetworkCall) { lock.Lock(); calls = append(calls, call); lock.Unlock() })
	device, err := o.Authority.Device(t.Context(), hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	attempt := runAttemptForTest(t, o, t.Context(), run, definition, definition.Manifest[0], device, hold, attemptNetwork{sessionID: session.SessionID}, 0, "", "", runCellForTest(t, run, device.DeviceID))
	if attempt.Lifecycle != "completed" || attempt.SealedAt == "" {
		t.Fatal("actual Author SDK backend test failed", attempt)
	}
	if len(attempt.Checks) != 1 || attempt.Checks[0].Status != "pass" || attempt.Checks[0].Assertion == nil || attempt.Checks[0].Assertion.Backend == nil || attempt.Checks[0].Assertion.Backend.Origin != right.URL {
		t.Fatal("author check lost actual selected origin", attempt.Checks)
	}
	if leftCalls.Load() != 1 || rightCalls.Load() != 3 || liveOnlyCalls.Load() != 0 {
		t.Fatal("SDK selection escaped frozen origins or replayed", leftCalls.Load(), rightCalls.Load(), liveOnlyCalls.Load())
	}
	lock.Lock()
	defer lock.Unlock()
	var backendCalls []workerNetworkCall
	for _, call := range calls {
		if call.operation == "backend" {
			backendCalls = append(backendCalls, call)
		}
	}
	if len(backendCalls) != 5 {
		t.Fatal("backend SDK operation count", backendCalls)
	}
	if _, present := backendCalls[3].params["origin"]; present {
		t.Fatal("SDK invented a selected origin for omission", backendCalls[3])
	}
	if backendCalls[0].params["origin"] != right.URL || backendCalls[1].params["origin"] != left.URL || backendCalls[2].params["origin"] != right.URL || backendCalls[4].params["origin"] != liveOnly.URL {
		t.Fatal("SDK lost exact explicit origin fields", backendCalls)
	}
	assertBackendOriginReceipts(t, o, []string{right.URL, left.URL, right.URL, right.URL})
}

// This fixture supplies only the local RPC transport. Authentication, frozen
// scope validation, HTTP dispatch, checks, receipts and resource retirement are real.
func backendOriginRPC(t *testing.T, o *Orchestrator, observed func(workerNetworkCall)) string {
	t.Helper()
	directory, err := os.MkdirTemp("", "vlbo-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	socket := filepath.Join(directory, "engine.sock")
	listener, err := net.Listen("unix", socket)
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
			result, err = o.Op(r.Context(), principal, "w", request.Params.AttemptID, request.Params.Operation, request.Params.Params)
			observed(workerNetworkCall{attempt: request.Params.AttemptID, operation: request.Params.Operation, params: request.Params.Params, err: err})
		}
		if err != nil {
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": err.Error()}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"result": result})
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	return socket
}
