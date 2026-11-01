package recording

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"dev.vilox/engine/internal/appsdk"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

type recordingSDKCarrier struct {
	kind    string
	address string
	opens   atomic.Int32
}

func (c *recordingSDKCarrier) Plan(context.Context, contracts.Device, int, string) (devicestream.Plan, error) {
	return devicestream.Plan{Kind: c.kind, Metadata: map[string]string{}}, nil
}
func (c *recordingSDKCarrier) Open(ctx context.Context, r devicestream.Record) (net.Conn, string, error) {
	c.opens.Add(1)
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", c.address)
	return conn, devicestream.Proof("recorded-sdk-socket", r), err
}
func (*recordingSDKCarrier) Verify(context.Context, devicestream.Record) error { return nil }
func (*recordingSDKCarrier) Close(_ context.Context, r devicestream.Record) (string, error) {
	return devicestream.Proof("recorded-sdk-socket-closed", r), nil
}
func (*recordingSDKCarrier) ConfirmAbsent(_ context.Context, r devicestream.Record) (string, error) {
	return devicestream.Proof("recorded-sdk-socket-absent", r), nil
}

const recordingSDKBridge = `import sys,json,socket
client=None;reader=None
for line in sys.stdin:
 q=json.loads(line);op=q['operation'];out={'requestId':q['requestId'],'sessionId':'recorded-sdk-session','dispatched':False}
 if op=='connect':
  host,port=q['address'].rsplit(':',1);client=socket.create_connection((host,int(port)));reader=client.makefile('r')
 if op in ['connect','discover','call']:
  client.sendall((json.dumps(q)+'\n').encode());response=reader.readline()
  out.update(json.loads(response) if response else {'dispatched':True,'settlement':'unknown'})
 elif op=='close':
  client.close();out['state']='closed'
 print(json.dumps(out),flush=True)
`

type recordingSDKFixture struct {
	s        *Service
	h        contracts.Hold
	plugins  extensions.Manager
	carrier  *recordingSDKCarrier
	streams  *devicestream.Manager
	calls    atomic.Int32
	mu       sync.Mutex
	seen     []map[string]any
	wrapped  *blockedProvider
	identity atomic.Value
	close    func()
	manifest []byte
}

func recordingSDKSetup(t *testing.T) *recordingSDKFixture { return recordingSDKSetupKind(t, "socket") }
func recordingSDKSetupKind(t *testing.T, kind string) *recordingSDKFixture {
	t.Helper()
	ctx := context.Background()
	s, _, wrapped, h := fixture(t)
	var workspace contracts.Workspace
	if _, err := s.Store.Get(ctx, "workspace", "w", &workspace); err != nil {
		t.Fatal(err)
	}
	workspace.AllowedApps = map[string][]string{"android": {"second.app"}}
	if err := s.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	d, err := s.Authority.Device(ctx, h.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	d.DebugTarget = "recorded-sdk-target"
	d.ConnectionGeneration = "recorded-sdk-generation"
	d.Kind = "physical"
	if kind == "shared-host" {
		d.Kind = "simulator"
	}
	if err = s.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	manifest := extensions.Manifest{SchemaVersion: 1, ID: "recording-sdk", Version: "1.0.0", Name: "Recorded generic SDK", Kind: "cli", Command: "recording-sdk", Entrypoint: "bridge.py", Runtime: "python3", Commands: []extensions.Command{{Name: "sdk serve"}}, DeviceBridges: []extensions.DeviceBridge{{ID: "app-sdk", Command: "sdk serve", SchemaPath: "output.json", DevicePort: 19820}}}
	raw, _ := json.Marshal(manifest)
	for name, data := range map[string][]byte{"vilox-plugin.json": raw, "bridge.py": []byte(recordingSDKBridge), "output.json": []byte(`{"type":"object","required":["requestId","dispatched"],"properties":{"requestId":{"type":"string"},"dispatched":{"type":"boolean"}}}`)} {
		if err = os.WriteFile(filepath.Join(source, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	plugins := extensions.Manager{Root: t.TempDir(), Kind: "cli"}
	if _, err = plugins.Install(ctx, source, nil); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	f := &recordingSDKFixture{s: s, h: h, plugins: plugins, carrier: &recordingSDKCarrier{address: listener.Addr().String(), kind: kind}, wrapped: wrapped}
	f.identity.Store("opaque-recording-sdk")
	var sockets sync.Map
	t.Cleanup(func() { sockets.Range(func(k, v any) bool { k.(net.Conn).Close(); return true }) })
	go func() {
		for {
			conn, e := listener.Accept()
			if e != nil {
				return
			}
			sockets.Store(conn, true)
			go func() {
				defer conn.Close()
				defer sockets.Delete(conn)
				reader := bufio.NewScanner(conn)
				for reader.Scan() {
					var q map[string]any
					if json.Unmarshal(reader.Bytes(), &q) != nil {
						return
					}
					var out map[string]any
					if q["operation"] == "connect" || q["operation"] == "discover" {
						tools := []any{}
						for _, tool := range []string{"read", "write", "loss", "readLoss", "readError", "writeError"} {
							effect := "write"
							if tool == "read" || tool == "readLoss" || tool == "readError" {
								effect = "read"
							}
							tools = append(tools, map[string]any{"id": tool, "title": tool, "description": tool, "effect": effect, "parameters": map[string]any{"type": "object"}})
						}
						out = map[string]any{"state": "connected", "identity": map[string]any{"deviceId": f.identity.Load().(string)}, "tools": tools}
					} else {
						f.calls.Add(1)
						f.mu.Lock()
						f.seen = append(f.seen, q)
						f.mu.Unlock()
						if q["tool"] == "loss" || q["tool"] == "readLoss" {
							return
						}
						out = map[string]any{"dispatched": true, "settlement": "completed", "result": map[string]any{"actual": q["params"], "notAnExpectation": true}}
						if q["tool"] == "readError" || q["tool"] == "writeError" {
							out["error"] = map[string]any{"code": "RECORDED_TOOL_FAILED", "message": "Tool returned an explicit failure"}
						}
					}
					if json.NewEncoder(conn).Encode(out) != nil {
						return
					}
				}
			}()
		}
	}()
	f.manifest = raw
	f.attach(t, s.Store, s.Authority, raw)
	return f
}
func (f *recordingSDKFixture) attach(t *testing.T, db *store.Store, a *authority.Authority, manifest []byte) {
	t.Helper()
	ctx := context.Background()
	streams, err := devicestream.New(db, map[string]devicestream.Carrier{"android": f.carrier}, func(context.Context, string, string, string, string) (devicestream.Declaration, error) {
		return devicestream.Declaration{DevicePort: 19820, ManifestSHA256: digest.Hash(manifest)}, nil
	}, "recording-sdk-engine", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.streams = streams
	manager := appsdk.New(db, a, streams, f.plugins)
	f.s.Store = db
	f.s.Authority = a
	f.s.SDK = manager
	var closed atomic.Bool
	f.close = func() {
		if !closed.CompareAndSwap(false, true) {
			return
		}
		if err := manager.Close(ctx); err != nil {
			t.Error(err)
		}
		if err := streams.CloseOwned(ctx); err != nil {
			t.Error(err)
		}
		rows, err := db.List(ctx, "app_sdk_session", "w")
		if err != nil {
			t.Error(err)
			return
		}
		for _, raw := range rows {
			var session appsdk.Session
			if err = json.Unmarshal(raw, &session); err != nil {
				t.Error(err)
				continue
			}
			var closure contracts.ResourceClosure
			if _, err = db.GetInWorkspace(ctx, "closure", session.SessionID+":app_sdk_session", "w", &closure); err != nil || closure.Status != "closed" || closure.ProofRef == "" {
				t.Errorf("SDK closure not proved: %+v, %v", closure, err)
			}
			if session.ProcessOwner != nil && !errors.Is(syscall.Kill(session.ProcessOwner.PID, 0), syscall.ESRCH) {
				t.Errorf("actual SDK bridge %d was not reaped", session.ProcessOwner.PID)
			}
		}
	}
	t.Cleanup(f.close)
}
func sdkRecordingRequest(rec contracts.RecordingSession, id, tool string) Request {
	return Request{RecordingID: rec.RecordingID, OperationID: id, Operation: "app.sdk.call", Params: map[string]any{"pluginId": "recording-sdk", "pluginVersion": "1.0.0", "bridgeId": "app-sdk", "tool": tool, "params": map[string]any{"__proto__": map[string]any{"own": "字🙂"}, "constructor": "own data", "value": "原值🙂"}, "app": "second.app"}}
}
func assertSDKRecordingWire(t *testing.T, result contracts.RecordingInputResult) {
	t.Helper()
	if err := contracts.Validate("RecordingInputResult", result); err != nil {
		t.Fatal("public recording result", err)
	}
	if err := contracts.Validate("RecordingSession", result.Recording); err != nil {
		t.Fatal(err)
	}
}

func TestSDKRecordingPersistsReadAndMutationAndProducesRealTypeScript(t *testing.T) {
	f := recordingSDKSetup(t)
	ctx := context.Background()
	rec, err := f.s.Start(ctx, "w", "owner", f.h.HoldID, "SDK录制🙂")
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"read", "write"} {
		request := sdkRecordingRequest(rec, "recorded-"+tool, tool)
		result, e := f.s.Input(ctx, "w", "owner", request)
		if e != nil {
			t.Fatal(result, e)
		}
		assertSDKRecordingWire(t, result)
		if result.Sdk.Settlement != "completed" || result.Sdk.Effect != tool {
			t.Fatal(result)
		}
		if tool == "write" && result.Input.Settlement != "settled_ok" {
			t.Fatal(result)
		}
		if tool == "read" && result.Input.InputID != "" {
			t.Fatal("read acquired input", result)
		}
		count := f.calls.Load()
		again, e := f.s.Input(ctx, "w", "owner", request)
		if e != nil || f.calls.Load() != count || again.Sdk.SdkSessionID == "" {
			t.Fatal("repeated ID redispatched", again, e)
		}
		changed := request
		changed.Params = map[string]any{"tool": "write"}
		if _, e = f.s.Input(ctx, "w", "owner", changed); e == nil {
			t.Fatal("changed request reused original ID")
		}
		if _, e = f.s.Input(ctx, "w", "foreign", request); e == nil {
			t.Fatal("foreign principal obtained recorded result")
		}
	}
	if f.calls.Load() != 2 {
		t.Fatal(f.calls.Load())
	}
	f.close()
	root := f.s.Store.Root
	if err = f.s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	// The read result and recording source are durable; querying does not need
	// any bridge, plugin or current SDK connection after SQLite reopen.
	f.s.Store = db
	f.s.SDK = nil
	again, err := f.s.Input(ctx, "w", "owner", sdkRecordingRequest(rec, "recorded-read", "read"))
	if err != nil || again.Sdk.Settlement != "completed" || f.calls.Load() != 2 {
		t.Fatal(again, err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	a := authority.New(db, ev, []providers.Provider{f.wrapped})
	f.s.Authority = a
	o := orchestrator.New(db, a, authz.New(db), ev, nil, nil)
	f.s.SaveDraft = o.SaveDraft
	stopped, err := f.s.Stop(ctx, "w", "owner", rec.RecordingID)
	if err != nil || stopped.State != "stopped" || len(stopped.Steps) != 2 || stopped.Draft.CaseID == "" {
		t.Fatal(stopped, err)
	}
	if strings.Contains(stopped.Source, "notAnExpectation") || strings.Contains(stopped.Source, "expect(") || !strings.Contains(stopped.Source, `["__proto__"]`) {
		t.Fatal("result became expectation or request lost own property", stopped.Source)
	}
	if stopped.Steps[0].InputID != "" || stopped.Steps[1].InputID != "recorded-write" {
		t.Fatal(stopped.Steps)
	}
	// Exercise the ordinary draft -> TypeScript collector boundary, rather than
	// comparing generated source to a string golden.
	workers, definition := freezeRecordedSDK(t, f, stopped)
	f.attach(t, db, a, f.manifest)
	f.replay(t, workers, definition, "completed")
	if f.calls.Load() != 4 {
		t.Fatal("generated TypeScript did not execute exactly one read and one write", f.calls.Load())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, index := range []int{2, 3} {
		want, _ := json.Marshal(sdkRecordingRequest(rec, "", "read").Params["params"])
		actual, _ := json.Marshal(f.seen[index]["params"])
		if string(want) != string(actual) {
			t.Fatal("recorded request lost original JSON own properties", string(actual), string(want))
		}
	}
}

func TestSDKRecordingUnknownRetainsOriginalWithoutReplayOrDraft(t *testing.T) {
	for _, tool := range []string{"loss", "readLoss"} {
		t.Run(tool, func(t *testing.T) {
			f := recordingSDKSetup(t)
			ctx := context.Background()
			rec, err := f.s.Start(ctx, "w", "owner", f.h.HoldID, "unknown")
			if err != nil {
				t.Fatal(err)
			}
			q := sdkRecordingRequest(rec, "lost-"+tool, tool)
			result, err := f.s.Input(ctx, "w", "owner", q)
			if err != nil || result.Sdk.Settlement != "unknown" || result.Recording.PendingOperationID != q.OperationID || len(result.Recording.Steps) != 0 {
				t.Fatal(result, err)
			}
			assertSDKRecordingWire(t, result)
			f.close()
			root := f.s.Store.Root
			if err = f.s.Store.Close(); err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			ev, err := evidence.New(db)
			if err != nil {
				t.Fatal(err)
			}
			a := authority.New(db, ev, []providers.Provider{f.wrapped})
			f.attach(t, db, a, f.manifest)
			if err = f.s.SDK.Close(ctx); err != nil {
				t.Fatal(err)
			}
			count, opens := f.calls.Load(), f.carrier.opens.Load()
			again, err := f.s.Input(ctx, "w", "owner", q)
			if err != nil || again.Sdk.Settlement != "unknown" || f.calls.Load() != count || f.carrier.opens.Load() != opens {
				t.Fatal("unknown was replayed", again, err)
			}
			stopped, err := f.s.Stop(ctx, "w", "owner", rec.RecordingID)
			if err != nil || stopped.Draft.CaseID != "" || stopped.PendingOperationID != q.OperationID || stopped.State != "incomplete" {
				t.Fatal(stopped, err)
			}
		})
	}
}

func TestSDKRecordingStopBeforeReadAdmissionDoesNotDispatch(t *testing.T) {
	f := recordingSDKSetup(t)
	ctx := context.Background()
	rec, err := f.s.Start(ctx, "w", "owner", f.h.HoldID, "race")
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.s.Authority.Device(ctx, f.h.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	d.Control.CheckedAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	if err = f.s.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	f.wrapped.armed.Store(true)
	done := make(chan error, 1)
	go func() {
		_, e := f.s.Input(ctx, "w", "owner", sdkRecordingRequest(rec, "late-sdk-read", "read"))
		done <- e
	}()
	select {
	case <-f.wrapped.entered:
	case err := <-done:
		t.Fatal("no control boundary", err)
	case <-time.After(5 * time.Second):
		t.Fatal("control probe was not reached")
	}
	stopped, err := f.s.Stop(ctx, "w", "owner", rec.RecordingID)
	if err != nil || stopped.PendingOperationID != "late-sdk-read" || stopped.Draft.CaseID != "" {
		t.Fatal(stopped, err)
	}
	close(f.wrapped.release)
	<-done
	if f.calls.Load() != 0 || f.carrier.opens.Load() != 0 {
		t.Fatal("read crossed Stop", f.calls.Load(), f.carrier.opens.Load())
	}
	var input contracts.NativeInput
	if _, err = f.s.Store.Get(ctx, "input", "late-sdk-read", &input); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("read generated mutation input", input, err)
	}
}

func (f *recordingSDKFixture) replay(t *testing.T, workers *workersup.Supervisor, definition workersup.Definition, expectedStatus string) {
	t.Helper()
	ctx := context.Background()
	db := f.s.Store
	run := contracts.Run{RunID: "recorded-sdk-replay", WorkspaceID: "w", Kind: "regression", Lifecycle: "running", DefinitionHash: definition.DefinitionHash, DeviceIDs: []string{f.h.DeviceID}}
	hold := f.h
	hold.OwnerKind = "run"
	hold.OwnerID = run.RunID
	if err := db.Batch(ctx, []store.Doc{{Kind: "hold", ID: hold.HoldID, Workspace: "w", Value: hold}, {Kind: "run", ID: run.RunID, Workspace: "w", Value: run}}, "test.recorded-sdk-replay", run.RunID, nil); err != nil {
		t.Fatal(err)
	}
	auth := authz.New(db)
	o := orchestrator.New(db, f.s.Authority, auth, f.s.Authority.Evidence, nil, workers)
	o.SDK = f.s.SDK
	dir, err := os.MkdirTemp("", "vlrec-")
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
		p, e := auth.Authenticate(r.Context(), r.Header.Get("Authorization"))
		var q struct {
			Method, WorkspaceID string
			Params              struct {
				AttemptID, Operation string
				Params               map[string]any
			}
		}
		decoder := json.NewDecoder(r.Body)
		decoder.UseNumber()
		if e == nil {
			e = decoder.Decode(&q)
		}
		if e == nil && (q.Method != "attempt.op" || q.WorkspaceID != "w") {
			e = errors.New("RECORDING_REPLAY_REQUEST_INVALID")
		}
		var result any
		if e == nil {
			result, e = o.Op(r.Context(), p, q.WorkspaceID, q.Params.AttemptID, q.Params.Operation, q.Params.Params)
		}
		if e != nil {
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": e.Error()}})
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
	attempt := contracts.Attempt{AttemptID: "recorded-sdk-replay-attempt", RunID: run.RunID, TestID: definition.Manifest[0].TestID, DeviceID: hold.DeviceID, HoldID: hold.HoldID, EpochAtStart: hold.Epoch, SessionIDAtStart: hold.SessionID, Lifecycle: "running", DefinitionHash: definition.DefinitionHash}
	if err = db.Put(ctx, "attempt", attempt.AttemptID, "w", attempt); err != nil {
		t.Fatal(err)
	}
	token, err := auth.Attempt(ctx, attempt.AttemptID, "w")
	if err != nil {
		t.Fatal(err)
	}
	result, err := workers.ExecuteAttempt(ctx, definition, attempt.TestID, attempt.AttemptID, attempt.DeviceID, token, 10*time.Second)
	if result["status"] != expectedStatus {
		t.Fatal("actual Worker replay status", result, err)
	}
	if expectedStatus == "error" {
		if err == nil || err.Error() != "APP_SDK_REGISTRATION_IDENTITY_MISMATCH" || result["error"] != "APP_SDK_REGISTRATION_IDENTITY_MISMATCH" {
			t.Fatal("changed SDK identity was not explicitly refused", result, err)
		}
		var diagnostic *workersup.AuthorError
		if !errors.As(err, &diagnostic) || diagnostic.Phase != "attempt" || diagnostic.Code != "APP_SDK_REGISTRATION_IDENTITY_MISMATCH" || len(diagnostic.Failures) != 1 || diagnostic.Failures[0].Code != diagnostic.Code {
			t.Fatal("SDK operation error lost its original diagnostic code", diagnostic, err)
		}
	} else if err != nil {
		t.Fatal("actual Worker replay", result, err)
	}
	inputs, err := db.List(ctx, "input", "w")
	if err != nil {
		t.Fatal(err)
	}
	replayed := 0
	for _, raw := range inputs {
		var input contracts.NativeInput
		if err = json.Unmarshal(raw, &input); err != nil {
			t.Fatal(err)
		}
		if input.AttemptID != attempt.AttemptID {
			continue
		}
		replayed++
		payload, ok := input.Payload.(map[string]any)
		if !ok || payload["app"] != "second.app" || input.InputID == "recorded-write" || input.CertaintyMode != "app_sdk" || input.Settlement != "settled_ok" {
			t.Fatal("SDK replay lost explicit App scope or reused recorded input", input)
		}
	}
	if expectedStatus == "error" && replayed != 0 {
		t.Fatal("SDK identity refusal created a mutation input", replayed)
	}
	if expectedStatus == "completed" && replayed != 1 {
		t.Fatal("read entered mutation ledger or write did not execute", replayed)
	}
	if err = f.s.SDK.CloseAttempt(ctx, "w", attempt.AttemptID); err != nil {
		t.Fatal(err)
	}
}

func TestSDKRecordingReservedWithoutInputNeverDispatchesAgain(t *testing.T) {
	f := recordingSDKSetup(t)
	ctx := context.Background()
	rec, err := f.s.Start(ctx, "w", "owner", f.h.HoldID, "crash reservation")
	if err != nil {
		t.Fatal(err)
	}
	q := sdkRecordingRequest(rec, "crashed-sdk-reservation", "read")
	raw, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	var private session
	revision, err := f.s.Store.GetInWorkspace(ctx, "recording_session", rec.RecordingID, "w", &private)
	if err != nil {
		t.Fatal(err)
	}
	private.PendingOperationID = q.OperationID
	op := operation{RecordingID: rec.RecordingID, Principal: "owner", RequestHash: digest.Hash(raw), Step: contracts.RecordedStep{OperationID: q.OperationID, Operation: q.Operation, Params: q.Params}}
	if err = f.s.Store.Batch(ctx, []store.Doc{{Kind: "recording_session", ID: rec.RecordingID, Workspace: "w", Expected: &revision, Value: private}, {Kind: "recording_operation", ID: q.OperationID, Workspace: "w", CreateOnly: true, Value: op}}, "test.recording-reserved", rec.RecordingID, nil); err != nil {
		t.Fatal(err)
	}
	again, err := f.s.Input(ctx, "w", "owner", q)
	if err != nil || again.Recording.PendingOperationID != q.OperationID || again.Sdk.SdkSessionID != "" || f.calls.Load() != 0 || f.carrier.opens.Load() != 0 {
		t.Fatal("a crashed reservation was treated as permission to dispatch", again, err)
	}
	stopped, err := f.s.Stop(ctx, "w", "owner", rec.RecordingID)
	if err != nil || stopped.PendingOperationID != q.OperationID || stopped.Draft.CaseID != "" {
		t.Fatal(stopped, err)
	}
}

func TestSDKRecordingCompletedToolFailuresAreNotRecordedAsSuccess(t *testing.T) {
	for _, tool := range []string{"readError", "writeError"} {
		t.Run(tool, func(t *testing.T) {
			f := recordingSDKSetup(t)
			ctx := context.Background()
			rec, err := f.s.Start(ctx, "w", "owner", f.h.HoldID, "failed tool")
			if err != nil {
				t.Fatal(err)
			}
			q := sdkRecordingRequest(rec, "failed-"+tool, tool)
			result, err := f.s.Input(ctx, "w", "owner", q)
			if err != nil || result.Sdk.Settlement != "completed" || result.Sdk.ErrorCode != "RECORDED_TOOL_FAILED" || len(result.Recording.Steps) != 0 || result.Recording.PendingOperationID != "" || result.Recording.State != "incomplete" {
				t.Fatal("completed failure became a recorded success", result, err)
			}
			assertSDKRecordingWire(t, result)
			if tool == "writeError" && result.Input.Settlement != "settled_error" {
				t.Fatal("mutation ledger lost its failure", result)
			}
			if _, err = f.s.Input(ctx, "w", "owner", q); err != nil || f.calls.Load() != 1 {
				t.Fatal("failed tool was replayed", err, f.calls.Load())
			}
		})
	}
}

func TestSDKRecordingCrashReservationCannotAdoptDifferentOriginalInput(t *testing.T) {
	f := recordingSDKSetup(t)
	ctx := context.Background()
	id := "existing-sdk-input"
	original, err := f.s.SDK.Call(ctx, "w", f.h.HoldID, "", id, "second.app", appsdk.CallRequest{PluginID: "recording-sdk", PluginVersion: "1.0.0", BridgeID: "app-sdk", Tool: "write", Params: map[string]any{"value": "original request"}})
	if err != nil || original.Input == nil || original.Input.Settlement != "settled_ok" {
		t.Fatal(original, err)
	}
	rec, err := f.s.Start(ctx, "w", "owner", f.h.HoldID, "crashed conflicting request")
	if err != nil {
		t.Fatal(err)
	}
	q := sdkRecordingRequest(rec, id, "write")
	raw, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	var private session
	revision, err := f.s.Store.GetInWorkspace(ctx, "recording_session", rec.RecordingID, "w", &private)
	if err != nil {
		t.Fatal(err)
	}
	private.PendingOperationID = id
	op := operation{RecordingID: rec.RecordingID, Principal: "owner", RequestHash: digest.Hash(raw), Step: contracts.RecordedStep{OperationID: id, Operation: q.Operation, Params: q.Params}}
	if err = f.s.Store.Batch(ctx, []store.Doc{{Kind: "recording_session", ID: rec.RecordingID, Workspace: "w", Expected: &revision, Value: private}, {Kind: "recording_operation", ID: id, Workspace: "w", CreateOnly: true, Value: op}}, "test.crashed-conflicting-reservation", rec.RecordingID, nil); err != nil {
		t.Fatal(err)
	}
	result, err := f.s.Input(ctx, "w", "owner", q)
	if err == nil || len(result.Recording.Steps) != 0 || result.Input.InputID != "" || f.calls.Load() != 1 {
		t.Fatal("different original request was recorded or replayed", result, err)
	}
	stopped, err := f.s.Stop(ctx, "w", "owner", rec.RecordingID)
	if err == nil || len(stopped.Steps) != 0 || stopped.Draft.CaseID != "" || f.calls.Load() != 1 {
		t.Fatal(stopped, err)
	}
}

func TestSDKRecordingPriorReadQueryCannotReturnDifferentPendingOperation(t *testing.T) {
	f := recordingSDKSetup(t)
	ctx := context.Background()
	rec, err := f.s.Start(ctx, "w", "owner", f.h.HoldID, "read then unknown")
	if err != nil {
		t.Fatal(err)
	}
	first := sdkRecordingRequest(rec, "known-read", "read")
	known, err := f.s.Input(ctx, "w", "owner", first)
	if err != nil || known.Sdk.Settlement != "completed" {
		t.Fatal(known, err)
	}
	lost := sdkRecordingRequest(rec, "later-unknown-write", "loss")
	unknown, err := f.s.Input(ctx, "w", "owner", lost)
	if err != nil || unknown.Sdk.Settlement != "unknown" {
		t.Fatal(unknown, err)
	}
	again, err := f.s.Input(ctx, "w", "owner", first)
	if err != nil || again.Sdk.Effect != "read" || again.Sdk.Settlement != "completed" || again.Input.InputID != "" || again.Recording.PendingOperationID != lost.OperationID || f.calls.Load() != 2 {
		t.Fatal("query returned a different operation's result", again, err)
	}
}

func freezeRecordedSDK(t *testing.T, f *recordingSDKFixture, stopped contracts.RecordingSession) (*workersup.Supervisor, workersup.Definition) {
	t.Helper()
	ctx := context.Background()
	db := f.s.Store
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
	}
	protocolPath := filepath.Join(filepath.Dir(bootstrap), "generated", "protocol.js")
	runtimeHash, err := exec.Command(node, "--input-type=module", "-e", `import {pathToFileURL} from 'node:url'; const {SCHEMA_HASH}=await import(pathToFileURL(process.argv[1]).href); process.stdout.write(SCHEMA_HASH)`, protocolPath).CombinedOutput()
	if err != nil || string(runtimeHash) != contracts.SchemaHash {
		t.Fatal("Worker runtime SchemaHash is not this compiled Engine contract", string(runtimeHash), contracts.SchemaHash, err)
	}
	source, err := os.ReadFile(filepath.Join(filepath.Dir(bootstrap), "..", "src", "generated", "protocol.ts"))
	if err != nil || !strings.Contains(string(source), `export const SCHEMA_HASH = "`+contracts.SchemaHash+`";`) {
		t.Fatal("Worker source and compiled runtime differ", err)
	}
	t.Logf("Worker source/runtime SchemaHash=%s; Engine runtime SchemaHash=%s", string(runtimeHash), contracts.SchemaHash)
	workers := &workersup.Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
	t.Cleanup(func() { workers.Close(ctx) })
	var workspace contracts.Workspace
	if _, err = db.Get(ctx, "workspace", "w", &workspace); err != nil {
		t.Fatal(err)
	}
	workspace.Root = t.TempDir()
	if err = db.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	o := orchestrator.New(db, f.s.Authority, authz.New(db), f.s.Authority.Evidence, nil, workers)
	version, err := o.Freeze(ctx, "w", stopped.Draft.CaseID, "", &stopped.Draft.Revision, "")
	if err != nil {
		t.Fatal("actual recorded draft TypeScript freeze", err)
	}
	var definition workersup.Definition
	if _, err = db.GetInWorkspace(ctx, "definition", version.DefinitionHash, "w", &definition); err != nil {
		t.Fatal(err)
	}
	if len(definition.Manifest) != 1 || len(definition.Manifest[0].Options.Requires) != 0 {
		t.Fatal("SDK read became an assertion", definition.Manifest)
	}
	return workers, definition
}

func TestSDKRecordingPinsPairedSharedHostIdentityForNewWorker(t *testing.T) {
	for _, changed := range []bool{false, true} {
		name := "same opaque identity"
		if changed {
			name = "changed opaque identity"
		}
		t.Run(name, func(t *testing.T) {
			f := recordingSDKSetupKind(t, "shared-host")
			ctx := context.Background()
			connected, err := f.s.SDK.Connect(ctx, "w", f.h.HoldID, "", appsdk.ConnectRequest{PluginID: "recording-sdk", PluginVersion: "1.0.0", BridgeID: "app-sdk", App: "second.app", ExpectedSDKDeviceID: "opaque-recording-sdk"})
			if err != nil || connected.State != "ready" {
				t.Fatal("explicit shared-host pairing", connected, err)
			}
			rec, err := f.s.Start(ctx, "w", "owner", f.h.HoldID, "paired SDK录制")
			if err != nil {
				t.Fatal(err)
			}
			for _, tool := range []string{"read", "write"} {
				q := sdkRecordingRequest(rec, "shared-"+tool, tool)
				if _, exists := q.Params["expectedSDKDeviceId"]; exists {
					t.Fatal("fixture must omit per-call expected identity")
				}
				result, err := f.s.Input(ctx, "w", "owner", q)
				if err != nil {
					t.Fatal(result, err)
				}
				if len(result.Recording.Steps) == 0 || result.Recording.Steps[len(result.Recording.Steps)-1].Params["expectedSDKDeviceId"] != "opaque-recording-sdk" {
					t.Fatal("recording did not pin the verified opaque identity", result)
				}
				var operation operation
				if _, err = f.s.Store.GetInWorkspace(ctx, "recording_operation", q.OperationID, "w", &operation); err != nil || operation.SDKScopeID != connected.SessionID {
					t.Fatal("step identity came from a different core SDK scope", operation, connected, err)
				}
			}
			stopped, err := f.s.Stop(ctx, "w", "owner", rec.RecordingID)
			if err != nil || stopped.State != "stopped" {
				t.Fatal(stopped, err)
			}
			f.close()
			workers, definition := freezeRecordedSDK(t, f, stopped)
			f.attach(t, f.s.Store, f.s.Authority, f.manifest)
			status := "completed"
			wantCalls := int32(4)
			if changed {
				f.identity.Store("another-opaque-sdk")
				status = "error"
				wantCalls = 2
			}
			f.replay(t, workers, definition, status)
			if f.calls.Load() != wantCalls {
				t.Fatal("changed identity was dispatched or original identity did not replay", f.calls.Load(), wantCalls)
			}
		})
	}
}

func TestSDKRecordingExplicitPairCannotChangeTheVerifiedSession(t *testing.T) {
	f := recordingSDKSetupKind(t, "shared-host")
	ctx := context.Background()
	if _, err := f.s.SDK.Connect(ctx, "w", f.h.HoldID, "", appsdk.ConnectRequest{PluginID: "recording-sdk", PluginVersion: "1.0.0", BridgeID: "app-sdk", App: "second.app", ExpectedSDKDeviceID: "opaque-recording-sdk"}); err != nil {
		t.Fatal(err)
	}
	rec, err := f.s.Start(ctx, "w", "owner", f.h.HoldID, "explicit conflicting pair")
	if err != nil {
		t.Fatal(err)
	}
	request := sdkRecordingRequest(rec, "wrong-explicit-pair", "write")
	request.Params["expectedSDKDeviceId"] = "another-opaque-sdk"
	result, err := f.s.Input(ctx, "w", "owner", request)
	if err != nil || result.Recording.State != "incomplete" || len(result.Recording.Steps) != 0 || result.Input.InputID != "" || f.calls.Load() != 0 {
		t.Fatal("explicit pair widened an existing verified session", result, err)
	}
	assertSDKRecordingWire(t, result)
}
