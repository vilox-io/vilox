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
	"testing"
)

func TestNativeConnectionRequiresMatchingHelloAndValidObservation(t *testing.T) {
	for _, mode := range []string{"connected", "screen-only", "invalid-observation", "wrong-source"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			d := contracts.Device{DeviceID: "device", Platform: "android", Kind: "simulator", Epoch: "1", ProviderInstance: "native", JournalInstanceID: "journal", ControllerBinding: "controller", ConnectionGeneration: "1"}
			if mode == "screen-only" {
				d.Platform = "ios"
			}
			var pixels bytes.Buffer
			if err := png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 4, 8))); err != nil {
				t.Fatal(err)
			}
			observation := RawObservation{TreeStructure: "hierarchical", Tree: []contracts.UINode{}, Screenshot: pixels.Bytes(), AppContext: "dev.vilox.demo", ProviderInstance: d.ProviderInstance, Epoch: d.Epoch, CaptureSeq: "1", Viewport: map[string]any{"physicalSize": []int{4, 8}, "logicalSize": []int{4, 8}, "orientation": "portrait", "transform": []int{1, 0, 0, 1, 0, 0}}}
			observation.Capture, _ = json.Marshal(map[string]any{"method": "android-ax-bookends-v1", "source": map[string]any{"journalInstanceId": d.JournalInstanceID, "controllerBinding": d.ControllerBinding}, "peerTree": []contracts.UINode{}})
			if mode == "invalid-observation" {
				observation.Screenshot = nil
			}
			sourceHash := contracts.NativeSourceHashes[d.Platform]
			if mode == "wrong-source" {
				sourceHash = "other-build"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/hello":
					_ = json.NewEncoder(w).Encode(contracts.NativeHello{ProtocolVersion: contracts.ProtocolVersion, SchemaHash: contracts.SchemaHash, SourceHash: sourceHash, Device: d})
				case "/v1/observe":
					if mode == "screen-only" {
						// Exact native wire shape: a real screenshot can establish
						// a connection without inventing a hierarchy or keyboard.
						_ = json.NewEncoder(w).Encode(map[string]any{
							"capture":       map[string]any{"method": "screen-only-v1", "source": map[string]any{"journalInstanceId": d.JournalInstanceID, "controllerBinding": d.ControllerBinding}},
							"treeStructure": "hierarchical", "treeComplete": false, "tree": []contracts.UINode{},
							"screenshot": observation.Screenshot, "viewport": observation.Viewport,
							"appContext": "unknown", "captureSeq": "1",
							"providerInstance": d.ProviderInstance, "epoch": d.Epoch,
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
			result, err := provider.ConnectPrepared(ctx, record, 0, server.URL, d.ControllerBinding)
			wantReady := mode == "connected" || mode == "screen-only"
			if (err == nil) != wantReady {
				t.Fatal("incorrect preparation outcome", result, err)
			}
			if wantReady {
				// Subsequent observations use the same connection without bootstrap.
				observed, err := registry.Observe(ctx, result.Device)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "screen-only" && (observed.TreeComplete == nil || *observed.TreeComplete ||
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
				if (result.Binding["nativeIdentityVerified"] == true) != (mode == "invalid-observation") {
					t.Fatal("partial closure facts did not match validated hello", mode, result.Binding)
				}
			}
		})
	}
}
