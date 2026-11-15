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

// This carrier has no mutation methods and is never installed in Registry.
// The retained capture generation, not its unrelated UI session, owns reads.
type captureSourceObserver struct {
	agent  *providers.Agent
	device contracts.Device
	owner  contracts.NativeNetworkCaptureOwner
}

func (o *captureSourceObserver) Close() error { return o.agent.Close(context.Background()) }
func (o *captureSourceObserver) call(ctx context.Context, d contracts.Device, owner contracts.NativeNetworkCaptureOwner, method string, q, result any) error {
	if d.Platform != o.device.Platform || d.Kind != o.device.Kind || d.DeviceID != o.device.DeviceID || d.PreparationID != o.device.PreparationID || d.BootIdentity != o.device.BootIdentity || d.PlatformIdentityRef != o.device.PlatformIdentityRef || owner != o.owner || (method != "status" && method != "events") {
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
	if captureOwner(d, plan.Owner) != nil || r.DeviceID != d.DeviceID || r.PreparationID != plan.Owner.PreparationID || r.BaseDevice.Platform != d.Platform || r.BaseDevice.Kind != d.Kind || r.BaseDevice.PlatformIdentityRef != d.PlatformIdentityRef || providers.BindingString(r, "configurationPreparationId") != r.PreparationID || providers.BindingString(r, "processKey") != providers.ProcessKey(r) {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_PREPARATION_MISMATCH")
	}
	hostClosed, sourceRetained := false, false
	for _, resource := range r.Resources {
		if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || resource.OwnerScope != "studio" {
			continue
		}
		if resource.ResourceID == r.PreparationID+":native_transport" && resource.Kind == "native_transport" && resource.Status == "closed" && resource.ProofRef == "host-transport-closed:"+r.PreparationID {
			hostClosed = true
		}
		if resource.ResourceID == r.PreparationID+":android_native_process" && resource.Kind == "android_native_process" && resource.Status != "closed" && resource.ProofRef == "owned-instrumentation:"+r.PreparationID {
			sourceRetained = true
		}
	}
	var intent nativeProcessOwner
	if !hostClosed || !sourceRetained || readNativeReceipt(p.nativeReceiptPath(r, "intent"), &intent) != nil || intent != nativeOwner(r) || intent.BootIdentity != d.BootIdentity || !bootUUID.MatchString(intent.BootIdentity) {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_OWNER_UNCONFIRMED")
	}
	transport, err := p.verifiedPreparationTransport(ctx, r)
	if err != nil {
		return nil, err
	}
	transport.boot = intent.BootIdentity
	if err = p.verifyNativeReadScope(ctx, r, transport); err != nil {
		return nil, err
	}
	if err = p.verifyOwnedInstallation(ctx, r, transport); err != nil {
		return nil, err
	}
	bootstrap := providers.NewBootstrap(r.DeviceID, r.PreparationID, "127.0.0.1", 0, providers.AllowedApps(r))
	bootstrap.CommandScript, err = appCommandPath(r)
	if err != nil {
		return nil, err
	}
	if err = p.verifyConfiguration(ctx, transport, intent.UserID, bootstrap); err != nil {
		return nil, err
	}
	// A single diagnostic observation binds the signed bootstrap's actual
	// process/listener to the retained preparation. No startup wait or relaunch.
	raw, err := transport.shell(ctx, []string{"content", "query", "--user", intent.UserID, "--uri", "content://dev.vilox.mobile.bootstrap/diagnostics"})
	if err != nil {
		return nil, err
	}
	fields := nativeDiagnostic.FindStringSubmatch(strings.TrimSpace(string(raw)))
	if fields == nil || fields[1] != "listening" || fields[2] != r.PreparationID || fields[3] != "" {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_UNCONFIRMED")
	}
	port, err := strconv.ParseUint(fields[5], 10, 16)
	endpoint := "http://127.0.0.1:" + strconv.FormatUint(port, 10)
	if err != nil || port == 0 || endpoint != providers.BindingString(r, "endpoint") {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_ENDPOINT_CHANGED")
	}
	processes, err := nativeProcessInventory(ctx, transport)
	if err != nil {
		return nil, err
	}
	found := false
	user, _ := strconv.ParseUint(intent.UserID, 10, 32)
	for _, process := range processes {
		uid, _ := strconv.ParseUint(process.uid, 10, 32)
		if process.pid == fields[4] && uid/100000 == user && process.name == "dev.vilox.mobile" {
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
	// Agent.Close with Background has no cancellation branch: it returns nil
	// only after calls.Wait joins. A blocked join keeps Open (and the Engine's
	// registered scope) outstanding; an error never releases a live carrier.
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
	// Finish source qualification on the same transport after hello. Stopped UI
	// sessions remain readable; neither session/open nor SDK qualification occurs.
	if err = p.verifyNativeReadScope(ctx, r, transport); err != nil {
		return nil, err
	}
	agent.ConfigurationPreparationID = r.PreparationID
	return &captureSourceObserver{agent: agent, device: d, owner: plan.Owner}, nil
}
