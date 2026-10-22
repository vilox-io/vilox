package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestControlProbeChecksPinnedIdentityWithoutScanningInputHistory(t *testing.T) {
	device := contracts.Device{DeviceID: "device", Platform: "android", Epoch: "7", ProviderInstance: "provider", JournalInstanceID: "journal", ControllerBinding: "controller"}
	for _, field := range []string{"matching", "protocol", "schema", "source", "device", "provider", "journal", "controller", "epoch"} {
		t.Run(field, func(t *testing.T) {
			hello := contracts.NativeHello{ProtocolVersion: contracts.ProtocolVersion, SchemaHash: contracts.SchemaHash, SourceHash: contracts.NativeSourceHashes["android"], Device: device}
			switch field {
			case "protocol":
				hello.ProtocolVersion = "different"
			case "schema":
				hello.SchemaHash = "different"
			case "source":
				hello.SourceHash = "different"
			case "device":
				hello.Device.DeviceID = "different"
			case "provider":
				hello.Device.ProviderInstance = "different"
			case "journal":
				hello.Device.JournalInstanceID = "different"
			case "controller":
				hello.Device.ControllerBinding = "different"
			case "epoch":
				hello.Device.Epoch = "different"
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Path != "/v1/hello" {
					t.Error("control probe requested input history", r.URL.Path)
					http.Error(w, "unexpected history scan", http.StatusInternalServerError)
					return
				}
				var request map[string]string
				if json.NewDecoder(r.Body).Decode(&request) != nil || request["deviceId"] != device.DeviceID {
					t.Error("probe did not address the prepared device")
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(hello)
			}))
			defer server.Close()
			agent, err := NewAgent(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer agent.Close(context.Background())
			registry := NewRegistry()
			if err := registry.Bind(device, agent); err != nil {
				t.Fatal(err)
			}
			provider := PlatformProvider{Name: "android", Registry: registry}
			err = provider.ProbeControl(context.Background(), device)
			if (err == nil) != (field == "matching") || requests.Load() != 1 {
				t.Fatal("matching hello is the complete control fact; input history remains independent", err, requests.Load())
			}
		})
	}
}
