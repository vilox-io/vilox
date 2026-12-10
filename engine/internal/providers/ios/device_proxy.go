package ios

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

const captureProbeURL = "http://vilox.ca/"

func captureProbeFailure(proxy string, result *contracts.NativeNetworkProbeResult, cause error) error {
	detail := ""
	if cause != nil {
		detail = cause.Error()
	} else if result != nil && result.Error != "" {
		detail = result.Error
	} else if result != nil && result.StatusCode != 0 {
		detail = fmt.Sprintf("unexpected capture response status=%d contentType=%q bodyBytes=%d", result.StatusCode, result.ContentType, result.BodyBytes)
	} else {
		detail = "capture response unavailable"
	}
	return fmt.Errorf("IOS_PROXY_UNREACHABLE: Vilox capture is listening at %s, but the iPhone did not reach it through the system HTTP proxy (%s). Vilox attempted to configure 设置 → 无线局域网 → 当前网络 → 配置代理 → 手动 automatically; inspect the device network, Wi-Fi proxy state and capture listener before starting capture again", proxy, detail)
}

// VerifyCaptureProxy proves that a physical iPhone's Wi-Fi proxy actually
// proxy actually routes device traffic into Vilox capture. The probe is issued
// by the executor itself: URLSession honors the system HTTP proxy, and only
// Vilox capture truthfully answers http://vilox.ca/ with its CA.
func (p *Provider) VerifyCaptureProxy(ctx context.Context, d contracts.Device, proxy, sequence string) error {
	if d.Platform != "ios" || d.Kind != "physical" {
		return nil
	}
	if proxy == "" || d.SessionID == "" {
		return fmt.Errorf("IOS_PROXY_UNREACHABLE: prepare this iPhone on the devices page first; Vilox needs the prepared executor to verify that the Wi-Fi proxy %s really reaches capture", proxy)
	}
	if sequence == "" {
		return captureProbeFailure(proxy, nil, errors.New("native execution sequence unavailable"))
	}
	probeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	reply, err := p.Registry.ExecuteDiagnostic(probeCtx, d, contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		SessionID:       d.SessionID,
		Sequence:        sequence,
		Operation:       "probeNetwork",
		Params:          map[string]any{"url": captureProbeURL},
		TimeoutMs:       6000,
	})
	if err != nil {
		return captureProbeFailure(proxy, nil, err)
	}
	if reply.Status != "completed" {
		if reply.Code == "" {
			reply.Code = "NATIVE_NETWORK_PROBE_FAILED"
		}
		if reply.NetworkProbe != nil && reply.NetworkProbe.Error != "" {
			return captureProbeFailure(proxy, reply.NetworkProbe, nil)
		}
		return captureProbeFailure(proxy, reply.NetworkProbe, errors.New(reply.Code))
	}
	result := reply.NetworkProbe
	if result == nil {
		return captureProbeFailure(proxy, nil, errors.New("NATIVE_NETWORK_PROBE_RESULT_MISSING"))
	}
	if result.StatusCode == 200 && result.BodyBytes > 0 && strings.HasPrefix(strings.ToLower(result.ContentType), "application/x-x509-ca-cert") {
		return nil
	}
	return captureProbeFailure(proxy, result, nil)
}

// iOS simulators share the Mac system proxy managed by Netplane. A physical
// iPhone has no shell proxy write path, so the provider drives the system
// Wi-Fi settings through the prepared runner in the same owning layer as the
// Harmony WLAN flow.
func (p *Provider) SetDeviceProxy(ctx context.Context, d contracts.Device, address string) error {
	if d.Platform != "ios" || d.Kind != "physical" {
		return nil
	}
	return errors.New("IOS_PROXY_SEQUENCE_ALLOCATOR_UNAVAILABLE")
}

func (p *Provider) SetDeviceProxyWithSequence(ctx context.Context, d contracts.Device, address, initialSequence string, allocate func(deviceID string) (string, error)) error {
	if d.Platform != "ios" || d.Kind != "physical" {
		return nil
	}
	if initialSequence == "" {
		return errors.New("NATIVE_EXECUTION_SEQUENCE_REQUIRED")
	}
	return p.setDeviceProxyWithSequence(ctx, d, address, firstSequenceThenAllocate(initialSequence, allocate))
}

func (p *Provider) ClearDeviceProxy(ctx context.Context, d contracts.Device) error {
	if d.Platform != "ios" || d.Kind != "physical" {
		return nil
	}
	return errors.New("IOS_PROXY_SEQUENCE_ALLOCATOR_UNAVAILABLE")
}

func (p *Provider) ClearDeviceProxyWithSequence(ctx context.Context, d contracts.Device, address, initialSequence string, allocate func(deviceID string) (string, error)) error {
	if d.Platform != "ios" || d.Kind != "physical" {
		return nil
	}
	if initialSequence == "" {
		return errors.New("NATIVE_EXECUTION_SEQUENCE_REQUIRED")
	}
	return p.clearDeviceProxyWithSequence(ctx, d, address, firstSequenceThenAllocate(initialSequence, allocate))
}
