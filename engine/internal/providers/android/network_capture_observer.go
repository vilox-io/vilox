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
	agent *providers.Agent
}

func (o *captureSourceObserver) Close() error { return o.agent.Close(context.Background()) }

func (o *captureSourceObserver) call(ctx context.Context, _ contracts.Device, _ contracts.NativeNetworkCaptureOwner, method string, q, result any) error {
	return o.agent.Call(ctx, "network-capture/"+method, q, result)
}

func (o *captureSourceObserver) NetworkCaptureStatus(ctx context.Context, d contracts.Device, plan providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureStatusRequest) (contracts.NativeNetworkCaptureResult, error) {
	return captureStatus(o.call, ctx, d, plan, q)
}

func (o *captureSourceObserver) NetworkCaptureEvents(ctx context.Context, d contracts.Device, q contracts.NativeNetworkCaptureEventsRequest) (contracts.NativeNetworkCaptureEventsResult, error) {
	return captureEvents(o.call, ctx, d, q)
}

func (p *Provider) OpenNetworkCaptureSourceObserver(ctx context.Context, d contracts.Device, r contracts.PreparationRecord, plan providers.NetworkCapturePlan) (observer providers.NetworkCaptureSourceObserver, err error) {
	if captureOwner(d, plan.Owner) != nil || r.DeviceID != d.DeviceID || r.BaseDevice.Platform != d.Platform || r.BaseDevice.PlatformIdentityRef != d.PlatformIdentityRef {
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
		return nil, errors.New("Android capture source diagnostics do not match the preparation")
	}
	port, err := strconv.ParseUint(fields[5], 10, 16)
	if err != nil || port == 0 {
		return nil, errors.New("invalid Android capture source endpoint")
	}
	endpoint := "http://127.0.0.1:" + strconv.FormatUint(port, 10)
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
	return &captureSourceObserver{agent: agent}, nil
}
