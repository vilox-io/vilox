package harmony

import (
	"context"
	"errors"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type captureCleanupKey struct{}

type captureCleanupConnection struct {
	source contracts.PreparationRecord
	device contracts.Device
	owner  contracts.NativeNetworkCaptureOwner
	agent  *providers.Agent
}

func sameCaptureCleanupDevice(a, b contracts.Device) bool {
	return a.DeviceID == b.DeviceID && a.Platform == b.Platform && a.Kind == b.Kind &&
		a.PlatformIdentityRef == b.PlatformIdentityRef && a.PreparationID == b.PreparationID &&
		a.SessionID == b.SessionID && a.ConnectionGeneration == b.ConnectionGeneration &&
		a.BootIdentity == b.BootIdentity && a.DebugTarget == b.DebugTarget
}

// Preparation closure owns this connection, not the shared execution Registry.
// Only the original capture's status, Stop and finite journal can use it.
func (p *Provider) WithPreparationCaptureCleanup(ctx context.Context, r, source contracts.PreparationRecord, d contracts.Device, plan providers.NetworkCapturePlan, call func(context.Context) error) (resultErr error) {
	if r.State != "closing" || r.PreparationID != d.PreparationID || r.DeviceID != d.DeviceID ||
		d.Platform != "harmony" || !d.Fenced || d.Presence.Status != "present" || d.ActiveInputID != "" ||
		d.SessionID == "" || d.ConnectionGeneration == "" || !sameCaptureCleanupDevice(r.CandidateDevice, d) ||
		plan.Platform != "harmony" || plan.Owner.DeviceID != d.DeviceID || plan.Owner.PreparationID != source.PreparationID ||
		providers.BindingString(r, "configurationPreparationId") != source.PreparationID || providers.BindingString(source, "configurationPreparationId") != source.PreparationID || source.DeviceID != d.DeviceID || source.WorkspaceID != r.WorkspaceID || source.Kind == "wireless" ||
		contracts.Validate("NativeNetworkCaptureOwner", plan.Owner) != nil || call == nil {
		return errors.New("HARMONY_CAPTURE_CLEANUP_AUTHORITY_REQUIRED")
	}
	if !validBootIdentity(d.BootIdentity) || providers.BindingString(r, "bootIdentity") != d.BootIdentity ||
		providers.BindingString(r, "sessionId") != d.SessionID || providers.BindingString(r, "connectionGeneration") != d.ConnectionGeneration {
		return errors.New("HARMONY_CAPTURE_CLEANUP_IDENTITY_CHANGED")
	}
	if err := p.validateOwnedNativeSource(ctx, source, d); err != nil {
		return err
	}
	if err := confirmedNativeSourceStartup(source); err != nil {
		return err
	}
	if err := nativeForwardBinding(d, r); err != nil {
		return err
	}
	foundSource := false
	for _, resource := range source.Resources {
		if resource.Kind != "harmony_native_process" {
			continue
		}
		if foundSource || resource.ResourceID != source.PreparationID+":harmony_native_process" || resource.OwnerID != source.PreparationID || resource.DeviceID != d.DeviceID ||
			(resource.Status != "pending" && resource.Status != "unresolved") {
			return errors.New("HARMONY_CAPTURE_CLEANUP_SOURCE_UNCONFIRMED")
		}
		foundSource = true
	}
	started, connected := false, false
	for _, step := range source.Steps {
		started = started || step.Kind == "launch" && step.State == "completed"
		connected = connected || step.Kind == "native_connect" && step.State == "completed"
	}
	if !foundSource || !started || !connected {
		return errors.New("HARMONY_CAPTURE_CLEANUP_SOURCE_UNCONFIRMED")
	}
	port := providers.BindingInt(r, "forwardPort")
	present, err := p.captureCleanupForwardPresent(ctx, d, port)
	if err != nil {
		return err
	}
	var agent *providers.Agent
	// The existing pending native_forward resource owns a restored tuple even
	// if this host exits. A pre-existing mapping is borrowed and never removed here.
	restoreAttempted := !present
	defer func() {
		closed, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if agent != nil {
			if err := agent.Close(closed); err != nil {
				resultErr = errors.Join(resultErr, err)
				return
			}
		}
		if restoreAttempted {
			resultErr = errors.Join(resultErr, p.closeCaptureCleanupForward(closed, d, port))
		}
	}()
	if restoreAttempted {
		if err := p.restoreForwardMapping(ctx, d, port, "tcp:37191"); err != nil {
			return err
		}
	}
	agent, err = providers.NewAgent(providers.BindingString(r, "endpoint"))
	if err != nil {
		return err
	}
	if err := p.verifyOwnedNativeSourceHello(ctx, source, d, agent); err != nil {
		return err
	}
	scope := &captureCleanupConnection{source: source, device: d, owner: plan.Owner, agent: agent}
	return call(context.WithValue(ctx, captureCleanupKey{}, scope))
}

func (p *Provider) callCaptureCleanup(ctx context.Context, scope *captureCleanupConnection, d contracts.Device, owner contracts.NativeNetworkCaptureOwner, method string, request, result any) error {
	if (method != "status" && method != "events" && method != "stop") || owner != scope.owner || !sameCaptureCleanupDevice(d, scope.device) {
		return errors.New("HARMONY_CAPTURE_CLEANUP_IDENTITY_CHANGED")
	}
	if err := p.verifyOwnedNativeSourceHello(ctx, scope.source, scope.device, scope.agent); err != nil {
		return err
	}
	err := scope.agent.Call(ctx, "network-capture/"+method, request, result)
	return errors.Join(err, p.verifyOwnedNativeSourceHello(ctx, scope.source, scope.device, scope.agent))
}

func (p *Provider) captureCleanupForwardPresent(ctx context.Context, d contracts.Device, port int) (bool, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "fport", "ls"}})
	if err != nil {
		return false, err
	}
	return nativeForwardPresent(raw, d.DebugTarget, "tcp:"+strconv.Itoa(port), "tcp:37191")
}

func (p *Provider) closeCaptureCleanupForward(ctx context.Context, d contracts.Device, port int) error {
	if err := p.verifyDeviceIdentity(ctx, d); err != nil {
		return err
	}
	present, err := p.captureCleanupForwardPresent(ctx, d, port)
	if err != nil || !present {
		return err
	}
	if _, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "fport", "rm", "tcp:" + strconv.Itoa(port), "tcp:37191"}}); err != nil {
		return err
	}
	present, err = p.captureCleanupForwardPresent(ctx, d, port)
	if err != nil {
		return err
	}
	if present {
		return errors.New("HARMONY_CAPTURE_CLEANUP_FORWARD_CLOSURE_UNCONFIRMED")
	}
	return p.verifyDeviceIdentity(ctx, d)
}
