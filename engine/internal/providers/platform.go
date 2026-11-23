package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"log/slog"
	"net"
	"strings"
	"syscall"
	"time"
)

// PlatformProvider uses official platform tools. Unverified input stays unavailable.
type PlatformProvider struct {
	Name, Tool  string
	Registry    *AgentRegistry
	DialAgent   func(context.Context, contracts.Device, string) (*Agent, error)
	RuntimeBoot func(context.Context, contracts.Device, contracts.NativeHello) (RuntimeBootIdentity, error)
	// HelloFailure diagnoses the first failed startup read without changing SDK or input outcomes.
	HelloFailure func(context.Context, contracts.PreparationRecord, error) error
}

// A runtime boot is separate from the execution session and the host's Agent.
// Source records which platform fact produced the opaque identity.
type RuntimeBootIdentity struct {
	Value, Source string
}

func (p *PlatformProvider) observeRuntimeBoot(ctx context.Context, d *contracts.Device, hello contracts.NativeHello) map[string]any {
	d.BootIdentity = ""
	var proof RuntimeBootIdentity
	err := errors.New("DEVICE_BOOT_IDENTITY_UNAVAILABLE")
	if p.RuntimeBoot != nil {
		proof, err = p.RuntimeBoot(ctx, *d, hello)
	}
	if err == nil && (proof.Value == "" || proof.Source == "") {
		err = errors.New("DEVICE_BOOT_IDENTITY_UNCONFIRMED")
	}
	if d.Readiness == nil {
		d.Readiness = map[string]contracts.Readiness{}
	}
	if err != nil {
		d.Readiness["boot"] = contracts.Readiness{Status: "unavailable", Basis: err.Error(), CheckedAt: store.Now()}
		return map[string]any{"bootIdentity": "", "bootIdentitySource": "", "bootIdentityError": err.Error()}
	}
	d.BootIdentity = proof.Value
	d.Readiness["boot"] = contracts.Readiness{Status: "ready", Basis: proof.Source, CheckedAt: store.Now()}
	return map[string]any{"bootIdentity": proof.Value, "bootIdentitySource": proof.Source, "bootIdentityError": ""}
}

func (p *PlatformProvider) openAgent(ctx context.Context, d contracts.Device, endpoint string) (*Agent, error) {
	if p.DialAgent != nil {
		return p.DialAgent(ctx, d, endpoint)
	}
	if err := p.verifyNativeEndpoint(ctx, d, endpoint); err != nil {
		return nil, err
	}
	return NewAgent(endpoint)
}

func (p *PlatformProvider) Platform() string       { return p.Name }
func (p *PlatformProvider) StudioInstance() string { return p.Registry.InstanceID }
func (p *PlatformProvider) ValidateInstallArtifact(context.Context, contracts.Device, string, string) error {
	return errors.New("INSTALL_QUALIFICATION_UNAVAILABLE")
}
func (p *PlatformProvider) Discover(ctx context.Context, selected ...contracts.Device) (Discovery, error) {
	args := []string{}
	switch p.Name {
	case "android":
		args = []string{"devices", "-l"}
	case "harmony":
		args = []string{"list", "targets", "-v"}
	case "ios":
		return DiscoverIOS(ctx, p.Tool)
	default:
		return Discovery{}, errors.New("unsupported platform")
	}
	b, e := Run(ctx, Command{Tool: p.Tool, Args: args, Timeout: 10 * time.Second})
	if e != nil {
		return Discovery{}, e
	}
	ids := [][2]string{}
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "[Empty]") {
			continue
		}
		status := "ready"
		if p.Name == "android" {
			if len(fields) < 2 {
				continue
			}
			if fields[1] != "device" {
				status = "needs_setup"
			}
		}
		ids = append(ids, [2]string{fields[0], status})
	}

	out := []contracts.Device{}
	for _, id := range ids {
		readiness := map[string]contracts.Readiness{}
		for _, c := range []string{"debug", "program", "native", "proxy"} {
			readiness[c] = contracts.Readiness{Status: "unknown", Basis: "not yet probed"}
		}
		readiness["debug"] = contracts.Readiness{Status: "needs_setup", Basis: "platform inventory observed; trust, developer mode and execution not inferred"}
		if id[1] == "ready" {
			readiness["debug"] = contracts.Readiness{Status: "unknown", Basis: "platform debug carrier present; native preparation is separate"}
		}
		kind, carrier, model := "unknown", "unknown", ""
		if strings.HasPrefix(id[0], "emulator-") && p.Name == "android" {
			kind, carrier = "simulator", "local"
		}
		if strings.Contains(id[0], ":") {
			carrier = "network"
		}
		if p.Name == "android" {
			for _, line := range strings.Split(string(b), "\n") {
				f := strings.Fields(line)
				if len(f) > 2 && f[0] == id[0] {
					for _, fact := range f[2:] {
						if strings.HasPrefix(fact, "model:") {
							model = strings.TrimPrefix(fact, "model:")
						}
						if strings.HasPrefix(fact, "usb:") {
							carrier = "usb"
						}
					}
				}
			}
		} else {
			for _, line := range strings.Split(string(b), "\n") {
				f := strings.Fields(line)
				if len(f) >= 3 && f[0] == id[0] {
					if f[1] == "USB" {
						carrier = "usb"
					}
					if f[1] == "TCP" {
						carrier = "network"
					}
					if f[2] != "Connected" {
						id[1] = "needs_setup"
						readiness["debug"] = contracts.Readiness{Status: "needs_setup", Basis: "HDC target is not connected"}
					}
				}
			}
		}
		out = append(out, contracts.Device{Kind: kind, PlatformIdentityRef: p.Name + ":" + id[0], DebugTarget: id[0], Platform: p.Name, Model: model, Epoch: "1", Readiness: readiness, Capabilities: map[string]contracts.Capability{}, Presence: contracts.DevicePresence{Carriers: []contracts.DeviceCarrier{{DebugTarget: id[0], Kind: carrier, State: "available"}}}})
	}
	return Discovery{Devices: out, CompletedKinds: []string{"physical", "simulator", "unknown"}}, nil
}
func (p *PlatformProvider) Observe(c context.Context, d contracts.Device, projection contracts.ObservationProjection, options CaptureOptions) (RawObservation, error) {
	return p.Registry.Observe(c, d, projection, options)
}

func (p *PlatformProvider) ObserveCandidate(c context.Context, d contracts.Device, options CaptureOptions) (contracts.NativeCandidate, error) {
	return p.Registry.ObserveCandidate(c, d, options)
}

var ErrNativeControlIdentityChanged = errors.New("NATIVE_CONTROL_IDENTITY_CHANGED")
var ErrNativeExecutorRestartRequired = errors.New("NATIVE_EXECUTOR_RESTART_REQUIRED")
var ErrNativeExecutionStopped = errors.New("NATIVE_EXECUTION_STOPPED")

func (p *PlatformProvider) ProbeControl(ctx context.Context, d contracts.Device) error {
	_, err := p.CurrentHello(ctx, d)
	return err
}

// CurrentHello reads the retained prepared source. It never reconnects or opens
// an execution session to obtain device facts.
func (p *PlatformProvider) CurrentHello(ctx context.Context, d contracts.Device) (hello contracts.NativeHello, resultErr error) {
	defer func() {
		if resultErr == nil {
			return
		}
		contextError := "none"
		switch ctx.Err() {
		case context.Canceled:
			contextError = "canceled"
		case context.DeadlineExceeded:
			contextError = "deadline_exceeded"
		}
		attributes := []any{"deviceId", d.DeviceID, "platform", d.Platform,
			"preparationId", d.PreparationID, "sessionId", d.SessionID,
			"connectionGeneration", d.ConnectionGeneration, "method", "hello",
			"causes", FailureCodes(resultErr), "diagnosticCauses", FailureCauses(resultErr), "contextError", contextError}
		var transport *TransportError
		if errors.As(resultErr, &transport) {
			attributes = append(attributes, "transportWritten", transport.Written)
		}
		var network net.Error
		if errors.As(resultErr, &network) {
			attributes = append(attributes, "timeout", network.Timeout())
		}
		var errno syscall.Errno
		if errors.As(resultErr, &errno) {
			attributes = append(attributes, "systemErrno", uint64(errno))
		}
		slog.WarnContext(ctx, "Native control hello failed", attributes...)
	}()
	if p.Registry == nil {
		return hello, errors.New("NATIVE_TRANSPORT_NOT_PREPARED")
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return hello, err
	}
	if agent.ConnectionGeneration() != d.ConnectionGeneration {
		return hello, ErrNativeControlIdentityChanged
	}
	if err = agent.Call(ctx, "hello", map[string]any{"deviceId": d.DeviceID}, &hello); err != nil {
		var protocol *ProtocolError
		if errors.As(err, &protocol) {
			return hello, errors.Join(ErrNativeControlIdentityChanged, err)
		}
		return hello, err
	}
	if ValidateHello(hello, d) != nil || hello.Session.SessionID != d.SessionID {
		return hello, ErrNativeControlIdentityChanged
	}
	switch hello.Session.State {
	case "restart_required":
		return hello, ErrNativeExecutorRestartRequired
	case "stopping", "stopped":
		return hello, ErrNativeExecutionStopped
	}
	// Liveness is a matching response from this prepared connection. Reading
	// and hashing the entire historical journal on every heartbeat would make
	// control depend on test history size. Settlement/recovery validate their
	// own journal proof; a healthy hello never settles or releases an input.
	return hello, nil
}
func (p *PlatformProvider) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	return p.Registry.Execute(ctx, d, command)
}
func (p *PlatformProvider) SessionStatus(ctx context.Context, d contracts.Device) (contracts.NativeExecutionStatus, error) {
	return p.Registry.SessionStatus(ctx, d)
}
func (p *PlatformProvider) StopSession(ctx context.Context, d contracts.Device) (contracts.NativeSessionStopResult, error) {
	return p.Registry.StopSession(ctx, d)
}
func (p *PlatformProvider) OpenSession(ctx context.Context, d contracts.Device) (contracts.NativeHello, error) {
	return p.Registry.OpenSession(ctx, d)
}
func (p *PlatformProvider) Reset(context.Context, contracts.Device, ResetRequest) (string, error) {
	return "", errors.New("RESET_GATE_NOT_VERIFIED")
}
func (p *PlatformProvider) Boot(ctx context.Context, d contracts.Device) (string, error) {
	if p.Name != "android" {
		return "", errors.New("BOOT_IDENTITY_GATE_NOT_VERIFIED")
	}
	id := d.DebugTarget
	b, e := Run(ctx, Command{Tool: p.Tool, Args: []string{"-s", id, "shell", "cat", "/proc/sys/kernel/random/boot_id"}})
	if e != nil {
		return "", e
	}
	boot := strings.TrimSpace(string(b))
	if len(boot) != 36 {
		return "", errors.New("boot identity missing")
	}
	return boot, nil
}

func (p *PlatformProvider) Reattach(ctx context.Context, d contracts.Device, preparation contracts.PreparationRecord) (contracts.Device, error) {
	endpoint, _ := preparation.BindingProof["endpoint"].(string)
	if p.Name == "ios" && d.Kind == "physical" {
		var err error
		endpoint, err = IOSControlEndpoint(ctx, p.Tool, d.DebugTarget)
		if err != nil {
			return d, err
		}
	}
	if endpoint == "" {
		return d, errors.New("NATIVE_BINDING_RECORD_REQUIRED")
	}
	agent, e := p.openAgent(ctx, d, endpoint)
	if e != nil {
		return d, e
	}
	retained := false
	defer func() {
		if !retained {
			_ = agent.Close(context.Background())
		}
	}()
	var hello contracts.NativeHello
	if e = agent.Call(ctx, "hello", map[string]any{"deviceId": d.DeviceID}, &hello); e != nil {
		return d, e
	}
	if ValidateHello(hello, d) != nil || hello.Session.SessionID != d.SessionID {
		return d, &ProtocolError{Code: "EXISTING_NATIVE_INSTANCE_NOT_VERIFIED"}
	}
	// A native HTTP server can outlive its shell-owned SDK observer. Qualify
	// that channel before admitting idle reuse; active history remains
	// attachable for status/stop without concurrent SDK work.
	if hello.Session.State == "idle" {
		if hello, e = p.qualifySDK(ctx, agent, d, hello); e != nil {
			// Qualification can itself discover a dead SDK channel. Retain the
			// matching session for result queries and its explicit restart state;
			// the failed probe alone never authorizes executor replacement.
			var status contracts.NativeHello
			if err := agent.Call(ctx, "hello", map[string]any{"deviceId": d.DeviceID}, &status); err != nil {
				return d, errors.Join(e, err)
			}
			if ValidateHello(status, d) != nil || status.Session.SessionID != d.SessionID || status.Session.State != "restart_required" {
				return d, e
			}
			hello = status
		}
	}
	if p.Name == "android" {
		agent.AndroidUserID = BindingString(preparation, "androidUserId")
	}
	if p.Name == "android" || p.Name == "harmony" || p.Name == "ios" {
		agent.ConfigurationPreparationID = BindingString(preparation, "configurationPreparationId")
		if agent.ConfigurationPreparationID == "" {
			return d, errors.New("NATIVE_CONFIGURATION_SOURCE_REQUIRED")
		}
	}
	if e = p.Registry.Replace(ctx, d, agent); e != nil {
		return d, e
	}
	retained = true
	d.ConnectionGeneration = agent.ConnectionGeneration()
	p.observeRuntimeBoot(ctx, &d, hello)
	d.Readiness["program"] = contracts.Readiness{Status: "ready", Basis: "same native instance over the platform debug carrier reattached without restarting Runner", CheckedAt: store.Now()}
	if hello.Session.State == "restart_required" || hello.Session.State == "stopped" || hello.Session.State == "stopping" {
		d.Control = contracts.DeviceControl{Status: "needs_attention", CheckedAt: store.Now(), SessionID: d.SessionID, Basis: "native session reports " + hello.Session.State}
	}
	return d, nil
}

// Qualification is distinct from control liveness: cached UI facts cannot
// prove that the original shell/Binder completion channel still exists.
func (p *PlatformProvider) qualifySDK(ctx context.Context, agent *Agent, d contracts.Device, before contracts.NativeHello) (contracts.NativeHello, error) {
	if p.Name != "android" && p.Name != "harmony" {
		return before, nil
	}
	var qualified contracts.NativeHello
	if err := agent.Call(ctx, "hello", contracts.NativeHelloRequest{DeviceID: d.DeviceID, VerifySDK: true}, &qualified); err != nil {
		return before, err
	}
	if ValidateHello(qualified, d) != nil || qualified.Session.SessionID != before.Session.SessionID || qualified.Session.State != "idle" {
		return before, &ProtocolError{Code: "NATIVE_QUALIFICATION_SESSION_CHANGED"}
	}
	return qualified, nil
}
