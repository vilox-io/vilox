package ios

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func TestWebViewForegroundRequiresOnePinnedNativeContextRead(t *testing.T) {
	for _, transport := range []string{"http", "tls"} {
		for _, scenario := range []string{
			"foreground", "wrong-device", "wrong-controller", "wrong-provider", "wrong-journal", "wrong-epoch", "wrong-app", "unknown-app",
			"missing-device", "missing-controller", "missing-provider", "missing-journal", "missing-epoch", "missing-app",
			"empty-app", "null-app", "non-string-app", "unknown-field", "bad-status", "invalid-json",
		} {
			t.Run(transport+"/"+scenario, func(t *testing.T) {
				d := contracts.Device{DeviceID: "device", ControllerBinding: "controller", ProviderInstance: "provider", JournalInstanceID: "journal", Epoch: "7", ConnectionGeneration: "3"}
				response := map[string]any{"deviceId": d.DeviceID, "controllerBinding": d.ControllerBinding, "providerInstance": d.ProviderInstance, "journalInstanceId": d.JournalInstanceID, "epoch": d.Epoch, "appContext": "dev.vilox.demo"}
				fields := map[string]string{"device": "deviceId", "controller": "controllerBinding", "provider": "providerInstance", "journal": "journalInstanceId", "epoch": "epoch", "app": "appContext"}
				if suffix, ok := strings.CutPrefix(scenario, "wrong-"); ok {
					response[fields[suffix]] = "different"
				}
				if suffix, ok := strings.CutPrefix(scenario, "missing-"); ok {
					delete(response, fields[suffix])
				}
				switch scenario {
				case "unknown-app":
					response["appContext"] = "unknown"
				case "empty-app":
					response["appContext"] = ""
				case "null-app":
					response["appContext"] = nil
				case "non-string-app":
					response["appContext"] = 7
				case "unknown-field":
					response["untrusted"] = "private-response-value"
				}
				var mu sync.Mutex
				paths := []string{}
				handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					paths = append(paths, r.URL.Path)
					mu.Unlock()
					if r.Method != http.MethodPost || r.URL.Path != "/v1/app-context" || r.Header.Get("Content-Type") != "application/json" {
						t.Errorf("unexpected native operation: %s %s", r.Method, r.URL.Path)
						http.Error(w, "unexpected operation", http.StatusBadRequest)
						return
					}
					var request map[string]any
					if json.NewDecoder(r.Body).Decode(&request) != nil || len(request) != 2 || request["controllerBinding"] != d.ControllerBinding || request["epoch"] != d.Epoch {
						t.Errorf("context request did not use the pinned controller and epoch: %#v", request)
					}
					if scenario == "bad-status" {
						http.Error(w, "private-native-error", http.StatusBadRequest)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					if scenario == "invalid-json" {
						_, _ = w.Write([]byte(`{"private-native-error":`))
						return
					}
					_ = json.NewEncoder(w).Encode(response)
				})
				server := httptest.NewUnstartedServer(handler)
				if transport == "tls" {
					server.StartTLS()
				} else {
					server.Start()
				}
				defer server.Close()
				// The production carrier constructor accepts owned HTTP debug
				// forwards. For TLS transport coverage only, use the test server's
				// trusted client; this changes no production endpoint policy.
				agent, err := providers.NewAgent(strings.Replace(server.URL, "https://", "http://", 1))
				if err != nil {
					t.Fatal(err)
				}
				if transport == "tls" {
					agent.BaseURL = server.URL
					agent.Control = server.Client()
				}
				registry := providers.NewRegistry()
				if err := registry.Bind(d, agent); err != nil {
					t.Fatal(err)
				}
				defer registry.CloseBinding(context.Background(), d)
				adapter := &iosWebViewAdapter{provider: New("unused-platform-tool", registry)}
				err = adapter.foreground(context.Background(), d, "dev.vilox.demo")
				if scenario == "foreground" {
					if err != nil {
						t.Fatal("matching native App context rejected", err)
					}
				} else if err == nil || err.Error() != "IOS_WEBVIEW_FOREGROUND_UNCONFIRMED" {
					t.Fatal("unproved context accepted or native details exposed", err)
				}
				mu.Lock()
				defer mu.Unlock()
				if len(paths) != 1 || paths[0] != "/v1/app-context" {
					t.Fatal("foreground proof performed extra capture, input, or retry", paths)
				}
			})
		}
	}
}

func TestWebViewForegroundNeverFallsBackFromMissingOrStaleBinding(t *testing.T) {
	registry := providers.NewRegistry()
	adapter := &iosWebViewAdapter{provider: New("unused-platform-tool", registry)}
	device := contracts.Device{DeviceID: "device", ControllerBinding: "controller", ProviderInstance: "provider", JournalInstanceID: "journal", Epoch: "7", ConnectionGeneration: "3"}
	if err := adapter.foreground(context.Background(), device, "dev.vilox.demo"); err == nil || err.Error() != "IOS_WEBVIEW_FOREGROUND_UNCONFIRMED" {
		t.Fatal("unprepared native context admitted", err)
	}
	var mu sync.Mutex
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		t.Error("unbound context made an HTTP request")
	}))
	defer server.Close()
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Bind(device, agent); err != nil {
		t.Fatal(err)
	}
	defer registry.CloseBinding(context.Background(), device)
	for _, field := range []string{"controller", "provider", "journal", "generation", "empty-epoch", "cancelled"} {
		t.Run(field, func(t *testing.T) {
			changed := device
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch field {
			case "controller":
				changed.ControllerBinding = "different"
			case "provider":
				changed.ProviderInstance = "different"
			case "journal":
				changed.JournalInstanceID = "different"
			case "generation":
				changed.ConnectionGeneration = "different"
			case "empty-epoch":
				changed.Epoch = ""
			case "cancelled":
				cancel()
			}
			if err := adapter.foreground(ctx, changed, "dev.vilox.demo"); err == nil || err.Error() != "IOS_WEBVIEW_FOREGROUND_UNCONFIRMED" {
				t.Fatal("changed context admitted", err)
			}
		})
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 0 {
		t.Fatal("context lookup escaped its original binding", requests)
	}
}
