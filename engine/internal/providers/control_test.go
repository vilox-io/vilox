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

func TestControlProbeReadsOnlyCurrentSessionWithoutInputHistory(t *testing.T) {
	device := contracts.Device{DeviceID: "device", Platform: "android", PreparationID: "prepare", SessionID: "session"}
	for _, field := range []string{"matching", "protocol", "device", "platform", "session", "state"} {
		t.Run(field, func(t *testing.T) {
			hello := contracts.NativeHello{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: device.DeviceID, Platform: device.Platform,
				Session: contracts.NativeExecutionStatus{SessionID: device.SessionID, State: "idle"}, Capabilities: map[string]contracts.Capability{}}
			switch field {
			case "protocol":
				hello.ProtocolVersion = "1.0.0"
			case "device":
				hello.DeviceID = "different"
			case "platform":
				hello.Platform = "ios"
			case "session":
				hello.Session.SessionID = "other"
			case "state":
				hello.Session.State = "invented"
			}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/v2/hello" {
					t.Error("control scanned history", r.URL.Path)
				}
				var request map[string]string
				if json.NewDecoder(r.Body).Decode(&request) != nil || len(request) != 1 || request["deviceId"] != device.DeviceID {
					t.Error("wrong device request", request)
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
			if err = registry.Bind(device, agent); err != nil {
				t.Fatal(err)
			}
			provider := PlatformProvider{Name: "android", Registry: registry}
			err = provider.ProbeControl(context.Background(), device)
			if (err == nil) != (field == "matching") || calls.Load() != 1 {
				t.Fatal(err, calls.Load())
			}
		})
	}
}
