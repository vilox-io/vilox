package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dev.vilox/engine/internal/api"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/payload"
	"dev.vilox/engine/internal/runtimecontrol"
	"dev.vilox/engine/internal/store"
)

func connectionRuntime(t *testing.T) (runtimecontrol.Launch, *api.Server, context.CancelFunc) {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "vilox-cli-connect-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	l := runtimecontrol.Launch{Paths: runtimecontrol.Paths{Root: filepath.Join(base, "registry")}, State: filepath.Join(base, "state"), Socket: filepath.Join(base, "r")}
	db, err := store.Open(l.State)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := &api.Server{Store: db, Auth: authz.New(db), Authority: authority.New(db, nil, nil), Socket: l.Socket, OperatorSocket: filepath.Join(base, "o")}
	instance := runtimecontrol.Instance{RuntimeID: "cli-connection", StoreID: "connection-store", StateRoot: l.State, Socket: s.Socket, OperatorSocket: s.OperatorSocket, PID: os.Getpid(), ProtocolVersion: contracts.ProtocolVersion, SchemaHash: contracts.SchemaHash, PayloadID: "current-payload"}
	s.Runtime, err = runtimecontrol.NewLifecycle(l.Paths, instance, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- s.Serve(ctx, func() error { close(ready); return nil }) }()
	select {
	case <-ready:
	case err := <-done:
		cancel()
		t.Fatal("UDS server failed before readiness", err)
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("UDS server did not become ready")
	}
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("UDS server did not stop")
		}
	})
	return l, s, cancel
}

func connectionPhase(t *testing.T, s *api.Server, phase string) {
	t.Helper()
	if phase == "ready" {
		return
	}
	if _, err := s.Runtime.Stop(context.Background(), "cli-connection", true); err != nil {
		t.Fatal(err)
	}
	if phase == "closing" {
		return
	}
	s.Runtime.SetShutdown(func(context.Context) error { return errors.New("RESOURCE_CLOSURE_UNCONFIRMED") }, nil)
	s.Runtime.StartStop()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		status, err := s.Runtime.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if status.Phase == phase {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("lifecycle did not publish resource closure failure", status)
		case <-time.After(time.Millisecond):
		}
	}
}

func connectionPayload(t *testing.T, l runtimecontrol.Launch, id string) {
	t.Helper()
	base := filepath.Join(filepath.Dir(l.State), "payload")
	manifest := payload.Manifest{Version: "0.1.0", ProtocolVersion: contracts.ProtocolVersion, BuildID: "connection-test", InstallationID: id, Files: map[string]payload.Entry{}}
	for _, name := range []string{"bin/vilox-engine", "bin/vilox", "node/bin/node", "worker/dist/runner.js", "worker/dist/index.js", "native/vilox-device.apk", "native/scrcpy-server", "compliance/NOTICE.txt", "compliance/sbom.json"} {
		full := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
		manifest.Files[name] = payload.Entry{Size: 7}
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, "manifest.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.Paths.Write("active", runtimecontrol.Installed{Manifest: path, Version: manifest.Version, BuildID: manifest.BuildID, InstallationID: id}); err != nil {
		t.Fatal(err)
	}
}

func TestEngineConnectionPreservesServerAdmissionOnRealUDS(t *testing.T) {
	for _, phase := range []string{"ready", "closing", "needs_attention"} {
		t.Run(phase, func(t *testing.T) {
			l, s, _ := connectionRuntime(t)
			connectionPayload(t, l, "current-payload")
			ctx := context.Background()
			const workspace = "connection-workspace"
			if err := s.Store.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
				t.Fatal(err)
			}
			device := contracts.Device{DeviceID: "connection-device", Platform: "android", Kind: "physical", Epoch: "fixture-epoch", PreparationID: "already-closed", Fenced: true}
			closed := contracts.PreparationRecord{PreparationID: device.PreparationID, DeviceID: device.DeviceID, WorkspaceID: workspace, State: "resources_closed", BaseDevice: device}
			if err := s.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
				t.Fatal(err)
			}
			if err := s.Store.Put(ctx, "preparation", closed.PreparationID, workspace, closed); err != nil {
				t.Fatal(err)
			}
			connectionPhase(t, s, phase)
			for _, start := range []bool{false, true} {
				c, err := runtimecontrol.Connect(ctx, l, start)
				if err != nil {
					t.Fatalf("connect start=%v: %v", start, err)
				}
				defer c.HTTP.CloseIdleConnections()
				if c.RestrictedSocket != s.Socket {
					t.Fatal("restricted socket identity was lost")
				}
				if _, err := c.Call(ctx, "workspace.list", "", map[string]any{}); err != nil {
					t.Fatal("read was blocked before server dispatch", err)
				}
				body, err := c.Call(ctx, "device.closePreparationResources", workspace, map[string]any{"preparationId": closed.PreparationID})
				var result contracts.PreparationRecord
				if err != nil || json.Unmarshal(body, &result) != nil || result.PreparationID != closed.PreparationID || result.State != "resources_closed" {
					t.Fatal("official closure did not reach Authority", string(body), err)
				}
				retired, err := s.Authority.Device(ctx, device.DeviceID)
				if err != nil || retired.PreparationID != "" || retired.Fenced || retired.Control.Status != "needs_attention" {
					t.Fatal("closed preparation retained its idle device publication", retired, err)
				}
				var failure *client.CallError
				if _, err := c.Call(ctx, "device.closePreparationResources", workspace, map[string]any{"preparationId": "missing"}); !errors.As(err, &failure) || failure.APIError.Code != "NOT_FOUND" {
					t.Fatal("closure bypassed durable record validation", err)
				}
				_, err = c.Call(ctx, "manual.input", workspace, map[string]any{"holdId": "missing", "operationId": "no-native-dispatch", "operation": "tap", "params": map[string]any{}})
				want := "ENGINE_CLOSING"
				if phase == "ready" {
					want = "NOT_FOUND"
				}
				if !errors.As(err, &failure) || failure.APIError.Code != want {
					t.Fatal("normal input lost actual server admission", phase, err)
				}
			}
			if phase != "ready" {
				if _, err := l.EnsureStarted(ctx); err == nil || err.Error() != "ENGINE_CLOSING" {
					t.Fatal("explicit engine start admitted a closing instance", err)
				}
			}
		})
	}
}

func TestEngineConnectionRejectsPayloadConflictWhileClosing(t *testing.T) {
	for _, phase := range []string{"ready", "closing", "needs_attention"} {
		t.Run(phase, func(t *testing.T) {
			l, s, _ := connectionRuntime(t)
			connectionPayload(t, l, "different-payload")
			connectionPhase(t, s, phase)
			if c, err := runtimecontrol.Connect(context.Background(), l, true); c != nil || err == nil || err.Error() != "RUNTIME_PAYLOAD_CONFLICT" {
				t.Fatal("active payload conflict was ignored", c, err)
			}
		})
	}
}

func TestEngineConnectionRejectsConflictingLiveIdentity(t *testing.T) {
	for _, conflict := range []string{"state", "runtime", "store", "version", "socket", "published_socket", "pid", "payload", "operator"} {
		t.Run(conflict, func(t *testing.T) {
			l, s, _ := connectionRuntime(t)
			connectionPhase(t, s, "needs_attention")
			var record runtimecontrol.Instance
			if err := l.Paths.Read("instance", &record); err != nil {
				t.Fatal(err)
			}
			want := "RUNTIME_IDENTITY_MISMATCH"
			switch conflict {
			case "state":
				l.State = filepath.Join(filepath.Dir(l.State), "different-state")
				want = "RUNTIME_STATE_ROOT_CONFLICT"
			case "runtime":
				record.RuntimeID = "another-runtime"
			case "store":
				record.StoreID = "another-store"
			case "version":
				record.SchemaHash = "different-schema"
				want = "RUNTIME_VERSION_CONFLICT"
			case "socket":
				l.Socket = filepath.Join(filepath.Dir(l.Socket), "different-socket")
				want = "RUNTIME_SOCKET_CONFLICT"
			case "published_socket":
				record.Socket = filepath.Join(filepath.Dir(l.Socket), "another-socket")
			case "pid":
				record.PID++
			case "payload":
				record.PayloadID = "another-payload"
			case "operator":
				record.OperatorSocket = filepath.Join(filepath.Dir(l.Socket), "missing-operator")
				want = "RUNTIME_STATE_UNCONFIRMED"
			}
			if err := l.Paths.Write("instance", record); err != nil {
				t.Fatal(err)
			}
			if c, err := runtimecontrol.Connect(context.Background(), l, true); c != nil || err == nil || err.Error() != want {
				t.Fatal("conflicting instance was connected", conflict, c, err)
			}
		})
	}
}

func TestEngineConnectionDoesNotRecoverUnknownOrStoppedInstances(t *testing.T) {
	t.Run("unreachable", func(t *testing.T) {
		l, _, cancel := connectionRuntime(t)
		before, err := os.ReadFile(filepath.Join(l.Paths.Root, "instance.json"))
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		for {
			if _, err := l.ReadStatus(ctx); err != nil && err.Error() == "RUNTIME_STATE_UNCONFIRMED" {
				break
			}
			if ctx.Err() != nil {
				t.Fatal("old runtime did not retire")
			}
		}
		if c, err := runtimecontrol.Connect(ctx, l, true); c != nil || err == nil || err.Error() != "RUNTIME_STATE_UNCONFIRMED" {
			t.Fatal("unknown runtime was implicitly replaced", c, err)
		}
		after, err := os.ReadFile(filepath.Join(l.Paths.Root, "instance.json"))
		if err != nil || string(after) != string(before) {
			t.Fatal("unknown runtime record changed", err)
		}
	})
	for _, phase := range []string{"stopped", "interrupted"} {
		t.Run(phase, func(t *testing.T) {
			l, s, _ := connectionRuntime(t)
			var result error
			want := "ENGINE_STOPPED"
			if phase == "interrupted" {
				result = errors.New("shutdown failed")
				want = "ENGINE_CLOSING"
			}
			if err := s.Runtime.Stopped(result); err != nil {
				t.Fatal(err)
			}
			if c, err := runtimecontrol.Connect(context.Background(), l, false); c != nil || err == nil || err.Error() != want {
				t.Fatal("read-only connection recovered an unavailable instance", phase, c, err)
			}
			if phase == "stopped" {
				// Auto-start still requires an installed runtime; this connector cannot
				// fabricate a replacement or turn a stopped receipt into a live one.
				want = "RUNTIME_NOT_INSTALLED"
			}
			if c, err := runtimecontrol.Connect(context.Background(), l, true); c != nil || err == nil || err.Error() != want {
				t.Fatal("unavailable instance was implicitly recovered", phase, c, err)
			}
		})
	}
}
