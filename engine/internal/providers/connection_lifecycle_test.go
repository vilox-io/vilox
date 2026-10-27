package providers

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestNativeConnectionPinsHelloWithoutRequiringAForegroundCapture(t *testing.T) {
	for _, mode := range []string{"connected", "screen-only", "invalid-observation", "wrong-device"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			d := contracts.Device{DeviceID: "device", Platform: "android", Kind: "simulator", Epoch: "1", SessionID: "session", ConnectionGeneration: "1"}
			if mode == "screen-only" {
				d.Platform = "ios"
			}
			var pixels bytes.Buffer
			if err := png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 4, 8))); err != nil {
				t.Fatal(err)
			}
			observation := RawObservation{TreeStructure: "hierarchical", Tree: []contracts.UINode{}, Screenshot: pixels.Bytes(), AppContext: "dev.vilox.demo", SessionID: d.SessionID, CaptureSeq: "1", Viewport: map[string]any{"physicalSize": []int{4, 8}, "logicalSize": []int{4, 8}, "orientation": "portrait", "transform": []int{1, 0, 0, 1, 0, 0}}, Projection: "combined"}
			observation.Capture, _ = json.Marshal(map[string]any{"method": "android-ax-bookends-v1", "source": map[string]any{"sessionId": d.SessionID}, "peerTree": []contracts.UINode{}})
			if mode == "invalid-observation" {
				observation.Screenshot = nil
			}
			hello := contracts.NativeHello{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: d.DeviceID, Platform: d.Platform,
				Session: contracts.NativeExecutionStatus{SessionID: d.SessionID, State: "idle"}, Capabilities: map[string]contracts.Capability{}}
			if mode == "wrong-device" {
				hello.DeviceID = "other-device"
			}
			var observations atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v2/hello":
					_ = json.NewEncoder(w).Encode(hello)
				case "/v2/observe":
					observations.Add(1)
					if mode == "screen-only" {
						// Exact native wire shape: a real screenshot can establish
						// a connection without inventing a hierarchy or keyboard.
						_ = json.NewEncoder(w).Encode(map[string]any{
							"capture":    map[string]any{"method": "pixels-only-v1", "source": map[string]any{"sessionId": d.SessionID}},
							"projection": "pixels",
							"screenshot": observation.Screenshot, "viewport": observation.Viewport,
							"appContext": "unknown", "captureSeq": "1",
							"sessionId": d.SessionID,
						})
						return
					}
					_ = json.NewEncoder(w).Encode(observation)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			registry := NewRegistry()
			registry.Root = t.TempDir()
			provider := &PlatformProvider{Name: d.Platform, Registry: registry}
			record := contracts.PreparationRecord{PreparationID: "prepare", DeviceID: d.DeviceID, Kind: "native", BaseDevice: d, Parameters: map[string]any{}}
			AddStep(&record, "native_connect", "native_transport")
			result, err := provider.ConnectPrepared(ctx, record, 0, server.URL)
			wantReady := mode != "wrong-device"
			if (err == nil) != wantReady {
				t.Fatal("incorrect preparation outcome", result, err)
			}
			if observations.Load() != 0 {
				t.Fatal("connection acquired a foreground capture")
			}
			if wantReady {
				// Subsequent observations use the same connection without bootstrap.
				projection := contracts.ObserveCombined
				if mode == "screen-only" {
					projection = contracts.ObservePixels
				}
				observed, err := registry.Observe(ctx, result.Device, projection, CaptureOptions{Keyboard: true})
				if err != nil {
					t.Fatal(err)
				}
				if mode == "invalid-observation" && ValidateObservation(observed, result.Device) == nil {
					t.Fatal("connected transport made an invalid capture acceptable")
				}
				if mode == "screen-only" && (observed.TreeComplete != nil ||
					observed.KeyboardVisible != nil || observed.AppContext != "unknown" || len(observed.Tree) != 0) {
					t.Fatal("screen-only connection manufactured UI facts", observed)
				}
				if err = registry.CloseBinding(ctx, result.Device); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err = registry.Get(d); err == nil {
					t.Fatal("failed provisioning published an available connection")
				}
				if result.Device.DeviceID != "" || len(result.Resources) != 0 {
					t.Fatal("failed provisioning published readiness", result)
				}
				if result.Binding["sessionId"] != nil {
					t.Fatal("partial closure facts did not match validated hello", mode, result.Binding)
				}
			}
		})
	}
}
