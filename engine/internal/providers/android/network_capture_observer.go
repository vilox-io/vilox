package android

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type captureSourceObserver struct {
	agent  *providers.Agent
	device contracts.Device
	owner  contracts.NativeNetworkCaptureOwner
}

func (o *captureSourceObserver) Close() error { return o.agent.Close(context.Background()) }

func (o *captureSourceObserver) call(ctx context.Context, d contracts.Device, owner contracts.NativeNetworkCaptureOwner, method string, q, result any) error {
	if d.Platform != "android" || d.DeviceID != o.device.DeviceID || d.PreparationID != o.device.PreparationID || owner != o.owner || (method != "status" && method != "events") {
		return errors.New("ANDROID_CAPTURE_SOURCE_OBSERVER_OWNER_CHANGED")
	}
	return o.agent.Call(ctx, "network-capture/"+method, q, result)
}

func (o *captureSourceObserver) NetworkCaptureStatus(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureStatusRequest) (contracts.NativeNetworkCaptureResult, error) {
	return captureStatus(o.call, ctx, d, plan, q)
}

func (o *captureSourceObserver) NetworkCaptureEvents(ctx context.Context, d contracts.Device, q contracts.NativeNetworkCaptureEventsRequest) (contracts.NativeNetworkCaptureEventsResult, error) {
	return captureEvents(o.call, ctx, d, q)
}

func (p *Provider) OpenNetworkCaptureSourceObserver(ctx context.Context, d contracts.Device, r contracts.PreparationRecord, plan providers.NetworkCapturePlan) (observer providers.NetworkCaptureSourceObserver, err error) {
	if captureOwner(d, plan.Owner) != nil || r.DeviceID != d.DeviceID || r.PreparationID != plan.Owner.PreparationID || r.BaseDevice.Platform != d.Platform || r.BaseDevice.PlatformIdentityRef != d.PlatformIdentityRef || providers.BindingString(r, "configurationPreparationId") != r.PreparationID {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_PREPARATION_MISMATCH")
	}
	transport, err := p.verifiedPreparationTransportForBoot(ctx, r, providers.BindingString(r, "androidNativeBootIdentity"))
	if err != nil {
		return nil, err
	}
	user := providers.BindingString(r, "androidUserId")
	raw, err := transport.shell(ctx, []string{"content", "query", "--user", user, "--uri", "content://dev.vilox.mobile.bootstrap/diagnostics"})
	if err != nil {
		return nil, err
	}
	fields := nativeDiagnostic.FindStringSubmatch(strings.TrimSpace(string(raw)))
	if fields == nil || fields[1] != "listening" || fields[2] != r.PreparationID || fields[3] != "" {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_UNCONFIRMED")
	}
	port, err := strconv.ParseUint(fields[5], 10, 16)
	if err != nil || port == 0 {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_ENDPOINT_CHANGED")
	}
	endpoint := "http://127.0.0.1:" + strconv.FormatUint(port, 10)
	processes, err := nativeProcessInventory(ctx, transport)
	if err != nil {
		return nil, err
	}
	userID, _ := strconv.ParseUint(user, 10, 32)
	found := false
	for _, process := range processes {
		uid, _ := strconv.ParseUint(process.uid, 10, 32)
		if process.pid == fields[4] && uid/100000 == userID && process.name == "dev.vilox.mobile" {
			found = true
		}
	}
	if !found {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_CHANGED")
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	agent, err := openNativeAgentOnTransport(endpoint, u, transport)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, agent.Close(context.Background()))
		}
	}()
	var hello contracts.NativeHello
	if err = agent.Call(ctx, "hello", map[string]any{"deviceId": d.DeviceID}, &hello); err != nil {
		return nil, err
	}
	if err = providers.ValidateHello(hello, d); err != nil {
		return nil, err
	}
	agent.ConfigurationPreparationID = r.PreparationID
	return &captureSourceObserver{agent: agent, device: d, owner: plan.Owner}, nil
}
