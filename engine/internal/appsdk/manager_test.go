package appsdk_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/appsdk"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

type sdkCarrier struct {
	address, kind string
	opens, closes atomic.Int32
}

func (c *sdkCarrier) Plan(context.Context, contracts.Device, int, string) (devicestream.Plan, error) {
	return devicestream.Plan{Kind: c.kind, Metadata: map[string]string{}}, nil
}
func (c *sdkCarrier) Open(ctx context.Context, r devicestream.Record) (net.Conn, string, error) {
	c.opens.Add(1)
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", c.address)
	return conn, devicestream.Proof("actual-sdk-socket", r), err
}
func (c *sdkCarrier) Verify(context.Context, devicestream.Record) error { return nil }
func (c *sdkCarrier) Close(_ context.Context, r devicestream.Record) (string, error) {
	c.closes.Add(1)
	return devicestream.Proof("actual-sdk-socket-closed", r), nil
}
func (c *sdkCarrier) ConfirmAbsent(_ context.Context, r devicestream.Record) (string, error) {
	return devicestream.Proof("actual-sdk-socket-absent", r), nil
}

const bridgeScript = `import sys,json,socket
client=None;source=None
for line in sys.stdin:
 r=json.loads(line);op=r['operation']
 out={'requestId':r['requestId'],'sessionId':'actual-sdk-session','dispatched':False}
 if op=='connect':
  host,port=r['address'].rsplit(':',1);client=socket.create_connection((host,int(port)));source=client.makefile('r')
 if op in ['connect','discover']:
  client.sendall((json.dumps({'operation':op})+'\n').encode());out.update(json.loads(source.readline()))
 elif op=='call':
  client.sendall((json.dumps(r)+'\n').encode());line=source.readline()
  if line:out.update(json.loads(line))
  else:out.update({'dispatched':True,'settlement':'unknown'})
 elif op=='close':
  client.close();out['state']='closed'
 print(json.dumps(out),flush=True)
`

type sdkFixture struct {
	m       *appsdk.Manager
	db      *store.Store
	a       *authority.Authority
	h       contracts.Hold
	plugin  extensions.Installed
	carrier *sdkCarrier
	streams *devicestream.Manager
	calls   atomic.Int32
	mu      sync.Mutex
	seen    []map[string]any
	entered chan struct{}
}

func sdkSetup(t *testing.T, kind string) *sdkFixture {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}}); err != nil {
		t.Fatal(err)
	}
	a := authority.New(db, ev, []providers.Provider{p})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	h, err := a.Acquire(ctx, "w", "fake-device", "manual-owner", "manual")
	if err != nil {
		t.Fatal(err)
	}
	d, err := a.Device(ctx, h.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	d.DebugTarget = "sdk-native-target"
	d.ConnectionGeneration = "connection-original"
	d.Kind = "physical"
	if kind == "shared-host" {
		d.Kind = "simulator"
	}
	if err = db.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	manifest := extensions.Manifest{SchemaVersion: 1, ID: "fixture-sdk", Version: "1.0.0", Name: "SDK", Kind: "cli", Command: "fixture-sdk", Entrypoint: "bridge.py", Runtime: "python3", Commands: []extensions.Command{{Name: "sdk serve"}}, DeviceBridges: []extensions.DeviceBridge{{ID: "app-sdk", Command: "sdk serve", SchemaPath: "output.json", DevicePort: 19820}}}
	raw, _ := json.Marshal(manifest)
	for name, data := range map[string][]byte{"vilox-plugin.json": raw, "bridge.py": []byte(bridgeScript), "output.json": []byte(`{"type":"object","required":["requestId","dispatched"],"properties":{"requestId":{"type":"string"},"dispatched":{"type":"boolean"}}}`)} {
		if err = os.WriteFile(filepath.Join(source, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	plugins := extensions.Manager{Root: t.TempDir(), Kind: "cli"}
	installed, err := plugins.Install(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	f := &sdkFixture{db: db, a: a, h: h, plugin: installed, entered: make(chan struct{}, 1)}
	var connections sync.Map
	t.Cleanup(func() { connections.Range(func(k, v any) bool { k.(net.Conn).Close(); return true }) })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			connections.Store(c, true)
			go func() {
				defer c.Close()
				defer connections.Delete(c)
				scanner := bufio.NewScanner(c)
				for scanner.Scan() {
					var q map[string]any
					if json.Unmarshal(scanner.Bytes(), &q) != nil {
						return
					}
					var out map[string]any
					if q["operation"] == "connect" || q["operation"] == "discover" {
						out = map[string]any{"state": "connected", "identity": map[string]any{"deviceId": "opaque-sdk-identity"}, "tools": []any{map[string]any{"id": "read", "title": "Read", "description": "Read", "effect": "read", "parameters": map[string]any{"type": "object"}}, map[string]any{"id": "write", "title": "Write", "description": "Write", "effect": "write", "parameters": map[string]any{"type": "object"}}, map[string]any{"id": "loss", "title": "Lost", "description": "Lost", "effect": "undeclared-effect", "parameters": map[string]any{"type": "object"}}, map[string]any{"id": "block", "title": "Block", "description": "Block", "effect": "write", "parameters": map[string]any{"type": "object"}}}}
					} else {
						f.calls.Add(1)
						f.mu.Lock()
						f.seen = append(f.seen, q)
						f.mu.Unlock()
						if q["tool"] != "read" {
							var input contracts.NativeInput
							_, e := db.Get(ctx, "input", q["requestId"].(string), &input)
							if e != nil || input.Settlement != "running" || input.CertaintyMode != "app_sdk" {
								out = map[string]any{"dispatched": true, "settlement": "unknown"}
								json.NewEncoder(c).Encode(out)
								return
							}
						}
						if q["tool"] == "loss" {
							return
						}
						if q["tool"] == "block" {
							f.entered <- struct{}{}
							_, _ = io.Copy(io.Discard, c)
							return
						}
						out = map[string]any{"dispatched": true, "settlement": "completed", "result": q["params"]}
					}
					if json.NewEncoder(c).Encode(out) != nil {
						return
					}
				}
			}()
		}
	}()
	f.carrier = &sdkCarrier{address: l.Addr().String(), kind: kind}
	streams, err := devicestream.New(db, map[string]devicestream.Carrier{"android": f.carrier}, func(context.Context, string, string, string, string) (devicestream.Declaration, error) {
		return devicestream.Declaration{DevicePort: 19820, ManifestSHA256: digest.Hash(raw)}, nil
	}, "sdk-test-engine", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { streams.CloseOwned(ctx) })
	f.streams = streams
	f.m = appsdk.New(db, a, streams, plugins)
	t.Cleanup(func() {
		if err := f.m.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return f
}
func sdkConnect(expected string) appsdk.ConnectRequest {
	return appsdk.ConnectRequest{PluginID: "fixture-sdk", PluginVersion: "1.0.0", BridgeID: "app-sdk", App: "dev.vilox.fixture", ExpectedSDKDeviceID: expected}
}
func sdkCall(tool string) appsdk.CallRequest {
	return appsdk.CallRequest{PluginID: "fixture-sdk", PluginVersion: "1.0.0", BridgeID: "app-sdk", Tool: tool, Params: map[string]any{"value": "字🙂", "constructor": "own"}}
}
func TestActualBridgeManagedStreamAndNativeLedger(t *testing.T) {
	f := sdkSetup(t, "socket")
	ctx := context.Background()
	s, err := f.m.Connect(ctx, "w", f.h.HoldID, "", sdkConnect(""))
	if err != nil {
		t.Fatal(s, err)
	}
	if err = contracts.Validate("AppSDKSession", s.Wire()); err != nil {
		t.Fatal(err)
	}
	read, err := f.m.Call(ctx, "w", f.h.HoldID, "", "read-one", "dev.vilox.fixture", sdkCall("read"))
	if err != nil || read.Effect != "read" || read.Input != nil || read.Settlement != "completed" {
		t.Fatal(read, err)
	}
	if err = contracts.Validate("AppSDKCallResult", read.Wire()); err != nil {
		t.Fatal("read-only SDK result lost its public wire shape", err)
	}
	if _, err = f.db.Get(ctx, "input", "read-one", new(contracts.NativeInput)); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("read entered mutation ledger", err)
	}
	write, err := f.m.Call(ctx, "w", f.h.HoldID, "", "write-one", "dev.vilox.fixture", sdkCall("write"))
	if err != nil || write.Input == nil || write.Input.Settlement != "settled_ok" || write.SDKSessionID != s.SDKSessionID {
		t.Fatal(write, err)
	}
	again, err := f.m.Call(ctx, "w", f.h.HoldID, "", "write-one", "dev.vilox.fixture", sdkCall("write"))
	if err != nil || again.Input.InputID != "write-one" || f.calls.Load() != 2 || f.carrier.opens.Load() != 1 {
		t.Fatal(again, err, f.calls.Load(), f.carrier.opens.Load())
	}
	if err = f.m.CloseHold(ctx, "w", f.h.HoldID); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"app_sdk_session", "device_stream"} {
		rows, err := f.db.List(ctx, "closure", "w")
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, raw := range rows {
			var c contracts.ResourceClosure
			json.Unmarshal(raw, &c)
			if c.Kind == kind {
				found = true
				if c.Status != "closed" || c.ProofRef == "" || c.OwnerScope != "manual" || c.OwnerID != f.h.OwnerID {
					t.Fatal(c)
				}
			}
		}
		if !found {
			t.Fatal("missing closure", kind)
		}
	}
	if _, err = f.m.Connect(ctx, "w", f.h.HoldID, "", sdkConnect("")); err == nil {
		t.Fatal("closed owner reconnected")
	}
}
func TestSharedHostRequiresExactOpaqueIdentityAndScopeGeneration(t *testing.T) {
	for _, expected := range []string{"", "different-opaque-identity", "opaque-sdk-identity"} {
		t.Run(expected, func(t *testing.T) {
			f := sdkSetup(t, "shared-host")
			ctx := context.Background()
			s, err := f.m.Connect(ctx, "w", f.h.HoldID, "", sdkConnect(expected))
			if expected != "opaque-sdk-identity" {
				if err == nil || f.calls.Load() != 0 {
					t.Fatal(s, err)
				}
				return
			}
			if err != nil || s.SDKDeviceID != "opaque-sdk-identity" {
				t.Fatal(s, err)
			}
			r, err := f.streams.Get(ctx, "w", s.StreamID)
			if err != nil || r.State != "ready" || r.Pairing == nil || r.Pairing.SDKIdentity != expected || r.PlatformIdentityRef == expected {
				t.Fatal(r, err)
			}
			if _, err = f.m.Call(ctx, "w", f.h.HoldID, "", "paired-read", "dev.vilox.fixture", sdkCall("read")); err != nil || f.carrier.opens.Load() != 1 {
				t.Fatal("omitted expectation lost explicit pairing", err)
			}
			d, _ := f.a.Device(ctx, f.h.DeviceID)
			d.ConnectionGeneration = "replacement"
			f.db.Put(ctx, "device", d.DeviceID, "", d)
			q := sdkCall("write")
			q.ExpectedSDKDeviceID = expected
			if _, err = f.m.Call(ctx, "w", f.h.HoldID, "", "changed", "dev.vilox.fixture", q); err == nil || f.calls.Load() != 1 {
				t.Fatal("generation changed but dispatched", err)
			}
		})
	}
}
func TestLostOrCancelledSDKWriteNeverReplaysAndCloseDoesNotSettleItsEffect(t *testing.T) {
	for _, tool := range []string{"loss", "block"} {
		t.Run(tool, func(t *testing.T) {
			f := sdkSetup(t, "socket")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var result appsdk.CallResult
			var err error
			done := make(chan struct{})
			go func() {
				defer close(done)
				result, err = f.m.Call(ctx, "w", f.h.HoldID, "", "original", "dev.vilox.fixture", sdkCall(tool))
			}()
			if tool == "block" {
				select {
				case <-f.entered:
					cancel()
				case <-time.After(5 * time.Second):
					t.Fatal("write did not reach SDK")
				}
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("SDK call did not retire")
			}
			if err == nil || result.Input == nil || result.Settlement != "unknown" {
				t.Fatal(result, err)
			}
			if err = f.m.CloseHold(context.Background(), "w", f.h.HoldID); err != nil {
				t.Fatal(err)
			}
			var input contracts.NativeInput
			if _, err = f.db.Get(context.Background(), "input", "original", &input); err != nil || input.Settlement != "interrupted" {
				t.Fatal(input, err)
			}
			d, _ := f.a.Device(context.Background(), f.h.DeviceID)
			if !d.Fenced {
				t.Fatal("unknown App effect lost device fence", d)
			}
			if _, err = f.m.Call(context.Background(), "w", f.h.HoldID, "", "original", "dev.vilox.fixture", sdkCall(tool)); err == nil || f.calls.Load() != 1 {
				t.Fatal("unknown effect replayed", err, f.calls.Load())
			}
		})
	}
}

func TestOriginalSDKInputQuerySurvivesUnknownClosedScopeAndManagerRestart(t *testing.T) {
	for _, state := range []string{"unknown", "closed", "restarted", "new-device-session"} {
		t.Run(state, func(t *testing.T) {
			f := sdkSetup(t, "socket")
			ctx := context.Background()
			original, err := f.m.Call(ctx, "w", f.h.HoldID, "", "original-query", "dev.vilox.fixture", sdkCall("loss"))
			if err == nil || original.Input == nil || original.Settlement != "unknown" {
				t.Fatal("fixture did not reach an unknown real SDK write", original, err)
			}
			if state != "unknown" {
				if err = f.m.CloseHold(ctx, "w", f.h.HoldID); err != nil {
					t.Fatal(err)
				}
			}
			if state == "new-device-session" {
				device, err := f.a.Device(ctx, f.h.DeviceID)
				if err != nil {
					t.Fatal(err)
				}
				device.SessionID, device.Epoch = "new-native-session", "new-epoch"
				if err = f.db.Put(ctx, "device", device.DeviceID, "", device); err != nil {
					t.Fatal(err)
				}
			}
			manager := f.m
			if state == "restarted" || state == "new-device-session" {
				root := f.db.Root
				if err = f.db.Close(); err != nil {
					t.Fatal(err)
				}
				db, err := store.Open(root)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { db.Close() })
				manager = appsdk.New(db, authority.New(db, nil, nil), nil, extensions.Manager{})
				if err = manager.Recover(ctx); err != nil {
					t.Fatal(err)
				}
			}
			queried, err := manager.Call(ctx, "w", f.h.HoldID, "", "original-query", "dev.vilox.fixture", sdkCall("loss"))
			if queried.Input == nil || queried.Input.InputID != original.Input.InputID || queried.Input.Settlement != original.Input.Settlement || queried.Settlement != "unknown" || queried.SDKSessionID != original.SDKSessionID || !queried.Dispatched || err == nil || err.Error() != "APP_SDK_UNCONFIRMED" {
				t.Fatal("original durable input facts were replaced by new admission", queried, err)
			}
			if f.calls.Load() != 1 || f.carrier.opens.Load() != 1 {
				t.Fatal("query reconnected or replayed", f.calls.Load(), f.carrier.opens.Load())
			}
			if err = contracts.Validate("AppSDKCallResult", queried.Wire()); err != nil {
				t.Fatal("unknown original input lost its public wire shape", err)
			}
		})
	}
}

func TestOriginalSDKInputCanBeQueriedWhileItsProducerIsStillRunning(t *testing.T) {
	f := sdkSetup(t, "socket")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.m.Call(ctx, "w", f.h.HoldID, "", "inflight-query", "dev.vilox.fixture", sdkCall("block"))
	}()
	select {
	case <-f.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("original producer did not enter the actual SDK")
	}
	queryCtx, stopQuery := context.WithTimeout(context.Background(), time.Second)
	defer stopQuery()
	result, err := f.m.Call(queryCtx, "w", f.h.HoldID, "", "inflight-query", "dev.vilox.fixture", sdkCall("block"))
	if err == nil || err.Error() != "APP_SDK_UNCONFIRMED" || result.Input == nil || result.Input.Settlement != "running" || result.Settlement != "unknown" || !result.Dispatched {
		t.Fatal("query waited on live transport or replaced its running fact", result, err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("original producer did not retire after cancellation")
	}
	if f.calls.Load() != 1 || f.carrier.opens.Load() != 1 {
		t.Fatal("in-flight query dispatched another request", f.calls.Load(), f.carrier.opens.Load())
	}
}

func TestOriginalSDKInputQueryChecksExactRequestAndPairWithoutLoadingPlugin(t *testing.T) {
	f := sdkSetup(t, "shared-host")
	ctx := context.Background()
	request := sdkCall("write")
	request.ExpectedSDKDeviceID = "opaque-sdk-identity"
	original, err := f.m.Call(ctx, "w", f.h.HoldID, "", "exact-query", "dev.vilox.fixture", request)
	if err != nil || original.Input == nil || original.Settlement != "completed" {
		t.Fatal(original, err)
	}
	if err = f.m.CloseHold(ctx, "w", f.h.HoldID); err != nil {
		t.Fatal(err)
	}
	manager := appsdk.New(f.db, f.a, f.streams, extensions.Manager{})
	if err = manager.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(f.plugin.Directory); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"opaque-sdk-identity", ""} {
		request.ExpectedSDKDeviceID = expected
		result, err := manager.Call(ctx, "w", f.h.HoldID, "", "exact-query", "dev.vilox.fixture", request)
		if err != nil || result.Input == nil || result.Input.InputID != original.Input.InputID || result.Settlement != "completed" || result.Result.(map[string]any)["value"] != "字🙂" {
			t.Fatal("original paired result required a live plugin or scope", result, err)
		}
		if err = contracts.Validate("AppSDKCallResult", result.Wire()); err != nil {
			t.Fatal("original facts lost their public wire shape", err)
		}
	}
	alias := f.h
	alias.HoldID = "different-hold-same-owner"
	if err = f.db.Put(ctx, "hold", alias.HoldID, "w", alias); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"workspace", "hold", "attempt", "app", "plugin", "version", "bridge", "tool", "params", "expectedPair"} {
		t.Run(field, func(t *testing.T) {
			workspace, hold, attempt, app := "w", f.h.HoldID, "", "dev.vilox.fixture"
			q := sdkCall("write")
			switch field {
			case "workspace":
				workspace = "foreign"
			case "hold":
				hold = alias.HoldID
			case "attempt":
				attempt = "other-attempt"
			case "app":
				app = "other.app"
			case "plugin":
				q.PluginID = "other-plugin"
			case "version":
				q.PluginVersion = "2.0.0"
			case "bridge":
				q.BridgeID = "other-bridge"
			case "tool":
				q.Tool = "loss"
			case "params":
				q.Params = map[string]any{"value": "changed"}
			case "expectedPair":
				q.ExpectedSDKDeviceID = "another-opaque-identity"
			}
			result, err := manager.Call(ctx, workspace, hold, attempt, "exact-query", app, q)
			if err == nil || result.Input != nil || result.Result != nil || result.SDKSessionID != "" {
				t.Fatal("conflicting request exposed original facts", result, err)
			}
		})
	}
	payload := original.Input.Payload.(map[string]any)["payload"].(map[string]any)
	sessionID := payload["sessionId"].(string)
	var session appsdk.Session
	if _, err = f.db.Get(ctx, "app_sdk_session", sessionID, &session); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"epoch", "nativeSession"} {
		t.Run(field, func(t *testing.T) {
			changed := session
			if field == "epoch" {
				changed.Epoch = "other-original-epoch"
			} else {
				changed.NativeSessionID = "other-original-native-session"
			}
			if err = f.db.Put(ctx, "app_sdk_session", sessionID, "w", changed); err != nil {
				t.Fatal(err)
			}
			result, err := manager.Call(ctx, "w", f.h.HoldID, "", "exact-query", "dev.vilox.fixture", sdkCall("write"))
			if err == nil || result.Input != nil || result.SDKSessionID != "" {
				t.Fatal("original input and SDK scope identity diverged", result, err)
			}
			if err = f.db.Put(ctx, "app_sdk_session", sessionID, "w", session); err != nil {
				t.Fatal(err)
			}
		})
	}
	delete(payload, "sessionId")
	if err = f.db.Put(ctx, "input", original.Input.InputID, "w", original.Input); err != nil {
		t.Fatal(err)
	}
	result, err := manager.Call(ctx, "w", f.h.HoldID, "", "exact-query", "dev.vilox.fixture", sdkCall("write"))
	if err == nil || result.Input != nil || result.SDKSessionID != "" {
		t.Fatal("missing core scope identity used a legacy lookup or reconnected", result, err)
	}
	if f.calls.Load() != 1 || f.carrier.opens.Load() != 1 {
		t.Fatal("original query or conflict reconnected or dispatched", f.calls.Load(), f.carrier.opens.Load())
	}
}
