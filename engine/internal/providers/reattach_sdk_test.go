package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestAndroidReattachVerifiesIdleSDKBeforeReplacingConnection(t *testing.T) {
	for _, mode := range []string{"healthy", "no-focused-app", "sdk-failed", "wrong-device", "wrong-session", "invalid-shape", "running", "stopping", "restart_required"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			d := contracts.Device{DeviceID: "device", Platform: "android", Kind: "simulator", Epoch: "1",
				SessionID: "session", PreparationID: "prepare", Readiness: map[string]contracts.Readiness{}}
			state := "idle"
			if mode == "running" || mode == "stopping" || mode == "restart_required" {
				state = mode
			}
			hello := contracts.NativeHello{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: d.DeviceID,
				Platform: d.Platform, Session: contracts.NativeExecutionStatus{SessionID: d.SessionID, State: state},
				Capabilities: map[string]contracts.Capability{}}
			if state == "running" || state == "stopping" {
				hello.Session.ActiveRequestID = "original-input"
			}
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v2/hello":
					_ = json.NewEncoder(w).Encode(hello)
				case "/v2/app-context":
					reads.Add(1)
					if mode == "sdk-failed" {
						w.WriteHeader(http.StatusInternalServerError)
						_, _ = w.Write([]byte(`{"code":"NATIVE_OBSERVATION_CAPTURE_FAILED","method":"app-context"}`))
						return
					}
					current := contracts.NativeAppContext{DeviceID: d.DeviceID, SessionID: d.SessionID, AppContext: "dev.vilox.demo"}
					if mode == "wrong-device" {
						current.DeviceID = "other-device"
					}
					if mode == "wrong-session" {
						current.SessionID = "other-session"
					}
					if mode == "invalid-shape" {
						_, _ = w.Write([]byte(`{"deviceId":"device","sessionId":"session"}`))
						return
					}
					if mode == "no-focused-app" {
						current.AppContext = "unknown"
					}
					_ = json.NewEncoder(w).Encode(current)
				default:
					t.Errorf("reattach sent an unexpected native command: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			registry := NewRegistry()
			old, err := NewAgent(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			if err = registry.Bind(d, old); err != nil {
				t.Fatal(err)
			}
			defer registry.CloseBinding(ctx, d)
			provider := &PlatformProvider{Name: "android", Registry: registry,
				DialAgent: func(context.Context, contracts.Device, string) (*Agent, error) { return NewAgent(server.URL) }}
			preparation := contracts.PreparationRecord{BindingProof: map[string]any{"endpoint": server.URL}}
			_, err = provider.Reattach(ctx, d, preparation)
			wantReady := mode != "sdk-failed" && mode != "wrong-device" && mode != "wrong-session" && mode != "invalid-shape"
			if (err == nil) != wantReady {
				t.Fatalf("ready=%v error=%v", wantReady, err)
			}
			bound, err := registry.Get(d)
			if err != nil || (bound != old) != wantReady {
				t.Fatalf("replacement published before verification: %v", err)
			}
			wantReads := int32(0)
			if state == "idle" {
				wantReads = 1
			}
			if reads.Load() != wantReads {
				t.Fatalf("SDK reads=%d want=%d; active inputs must remain status/stop attachable", reads.Load(), wantReads)
			}
		})
	}
}
