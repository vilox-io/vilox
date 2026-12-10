package ios

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func bindProbeExecutor(t *testing.T, registry *providers.AgentRegistry, device contracts.Device, reply contracts.NativeExecutionReply) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/execute" {
			http.NotFound(w, r)
			return
		}
		var command contracts.NativeCommand
		if err := json.NewDecoder(r.Body).Decode(&command); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if command.Operation != "probeNetwork" || command.Sequence == "" || command.SessionID != device.SessionID {
			http.Error(w, "unexpected probe command", http.StatusBadRequest)
			return
		}
		reply.RequestID = command.RequestID
		reply.SessionID = command.SessionID
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(server.Close)
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatalf("new agent: %v", err)
	}
	if err := registry.Bind(device, agent); err != nil {
		t.Fatalf("bind agent: %v", err)
	}
}

func physicalProbeDevice() contracts.Device {
	return contracts.Device{DeviceID: "device-test", Platform: "ios", Kind: "physical", SessionID: "session-test"}
}

func TestVerifyCaptureProxyAcceptsViloxCAResponse(t *testing.T) {
	registry := providers.NewRegistry()
	device := physicalProbeDevice()
	bindProbeExecutor(t, registry, device, contracts.NativeExecutionReply{
		Status: "completed",
		NetworkProbe: &contracts.NativeNetworkProbeResult{
			StatusCode:  200,
			BodyBytes:   321,
			ContentType: "application/x-x509-ca-cert",
		},
	})
	provider := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "ios", Registry: registry}}
	if err := provider.VerifyCaptureProxy(context.Background(), device, "192.0.2.10:9107", "1"); err != nil {
		t.Fatalf("verify capture proxy: %v", err)
	}
}

func TestVerifyCaptureProxyRejectsNonCaptureResponse(t *testing.T) {
	registry := providers.NewRegistry()
	device := physicalProbeDevice()
	bindProbeExecutor(t, registry, device, contracts.NativeExecutionReply{
		Status: "completed",
		NetworkProbe: &contracts.NativeNetworkProbeResult{
			StatusCode:  200,
			BodyBytes:   12,
			ContentType: "text/html; charset=utf-8",
		},
	})
	provider := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "ios", Registry: registry}}
	err := provider.VerifyCaptureProxy(context.Background(), device, "192.0.2.10:9107", "1")
	if err == nil || !strings.Contains(err.Error(), "IOS_PROXY_UNREACHABLE") {
		t.Fatalf("expected IOS_PROXY_UNREACHABLE, got %v", err)
	}
	if !strings.Contains(err.Error(), "配置代理") || !strings.Contains(err.Error(), "192.0.2.10:9107") {
		t.Fatalf("expected actionable proxy guidance, got %v", err)
	}
}

func TestVerifyCaptureProxyRejectsExecutorFailure(t *testing.T) {
	registry := providers.NewRegistry()
	device := physicalProbeDevice()
	bindProbeExecutor(t, registry, device, contracts.NativeExecutionReply{
		Status: "failed",
		Code:   "NATIVE_NETWORK_PROBE_FAILED",
		NetworkProbe: &contracts.NativeNetworkProbeResult{
			Error: "NSURLErrorDomain -1003",
		},
	})
	provider := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "ios", Registry: registry}}
	err := provider.VerifyCaptureProxy(context.Background(), device, "192.0.2.10:9107", "1")
	if err == nil || !strings.Contains(err.Error(), "NSURLErrorDomain -1003") {
		t.Fatalf("expected probe failure detail, got %v", err)
	}
}

func TestVerifyCaptureProxyRequiresPreparedSession(t *testing.T) {
	provider := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "ios", Registry: providers.NewRegistry()}}
	device := physicalProbeDevice()
	device.SessionID = ""
	err := provider.VerifyCaptureProxy(context.Background(), device, "192.0.2.10:9107", "1")
	if err == nil || !strings.Contains(err.Error(), "prepare this iPhone") {
		t.Fatalf("expected preparation guidance, got %v", err)
	}
}

func TestVerifyCaptureProxyRequiresSequence(t *testing.T) {
	provider := &Provider{PlatformProvider: &providers.PlatformProvider{Name: "ios", Registry: providers.NewRegistry()}}
	err := provider.VerifyCaptureProxy(context.Background(), physicalProbeDevice(), "192.0.2.10:9107", "")
	if err == nil || !strings.Contains(err.Error(), "native execution sequence unavailable") {
		t.Fatalf("expected sequence failure, got %v", err)
	}
}
