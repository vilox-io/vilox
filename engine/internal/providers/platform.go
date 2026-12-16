package providers

import (
	"context"
	"errors"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
	"log/slog"
	"net"
	"strings"
	"syscall"
	"time"
)

// PlatformProvider uses official platform tools. Unverified input stays unavailable.
type PlatformProvider struct {
	Name, Tool string
	Registry   *AgentRegistry
	DialAgent  func(context.Context, contracts.Device, string) (*Agent, error)
	// OpenPreparedAgent replaces how ConnectPrepared opens the executor for
	// one preparation. iOS physical devices use it to bind the CoreDevice
	// tunnel with per-connection address resolution instead of trusting the
	// address frozen at plan time; nil keeps the endpoint-fixed dial.
	OpenPreparedAgent func(context.Context, contracts.PreparationRecord, string) (*Agent, error)
	RuntimeBoot       func(context.Context, contracts.Device, contracts.NativeHello) (RuntimeBootIdentity, error)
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
		err = errors.New("device boot identity unavailable")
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

func (p *PlatformProvider) Platform() string { return p.Name }

func (p *PlatformProvider) NativeRegistry() *AgentRegistry { return p.Registry }

// ADB prints a multi-word placeholder while a transport has no serial.
// Keep its state and transport ID for validation, but it cannot be selected.
func ADBDeviceFields(line string) []string {
	fields := strings.Fields(line)
	if len(fields) >= 3 && fields[0] == "(no" && fields[1] == "serial" && fields[2] == "number)" {
		fields = fields[2:]
		fields[0] = ""
	}
	return fields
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
		if strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "[Empty]") {
			continue
		}
		var fields []string
		status := "ready"
		if p.Name == "android" {
			fields = ADBDeviceFields(line)
			if len(fields) < 2 || fields[0] == "" {
				continue
			}
			if fields[1] != "device" {
				status = "needs_setup"
			}
		} else {
			fields = strings.Fields(line)
			if len(fields) == 0 {
				continue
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
				f := ADBDeviceFields(line)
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
	return Discovery{Devices: out}, nil
}
func (p *PlatformProvider) Observe(c context.Context, d contracts.Device, projection contracts.ObservationProjection, options CaptureOptions) (RawObservation, error) {
	return p.Registry.Observe(c, d, projection, options)
}

// FollowForegroundAppContext reads the actually foreground App for manual
// device control. WebView and case ownership continue to call AppContext,
// which remains pinned to the case-selected application.
func (p *PlatformProvider) FollowForegroundAppContext(c context.Context, d contracts.Device) (string, error) {
	if p == nil || p.Registry == nil {
		return "", errors.New("native control registry unavailable")
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return "", err
	}
	return readAppContextScope(c, agent, d, true)
}

var ErrNativeExecutorRestartRequired = errors.New("NATIVE_EXECUTOR_RESTART_REQUIRED")
var ErrNativeExecutionStopped = errors.New("NATIVE_EXECUTION_STOPPED")

func (p *PlatformProvider) ProbeControl(ctx context.Context, d contracts.Device) error {
	verifySDK := p.Name == "android"
	hello, err := p.hello(ctx, d, verifySDK)
	if err != nil {
		return err
	}
	if !verifySDK {
		return nil
	}
	if err := ValidateHello(hello, d); err != nil {
		return err
	}
	if hello.Session.SessionID != d.SessionID {
		return errors.New("NATIVE_SESSION_CHANGED")
	}
	return nil
}

// CurrentHello reads the retained prepared source. It never reconnects or opens
// an execution session to obtain device facts.
func (p *PlatformProvider) CurrentHello(ctx context.Context, d contracts.Device) (hello contracts.NativeHello, resultErr error) {
	return p.hello(ctx, d, false)
}

func (p *PlatformProvider) hello(ctx context.Context, d contracts.Device, verifySDK bool) (hello contracts.NativeHello, resultErr error) {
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
			"method", "hello",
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
	if err = agent.Call(ctx, "hello", contracts.NativeHelloRequest{DeviceID: d.DeviceID, VerifySDK: verifySDK}, &hello); err != nil {
		return hello, err
	}
	switch hello.Session.State {
	case "restart_required":
		return hello, ErrNativeExecutorRestartRequired
	case "stopping", "stopped":
		return hello, ErrNativeExecutionStopped
	}
	// Liveness is a matching response from this prepared connection. Reading
	// the entire historical journal on every heartbeat would make control
	// depend on test history size.
	return hello, nil
}
func (p *PlatformProvider) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	return p.Registry.Execute(ctx, d, command)
}

// StopSession starts the runner-owned drain of abandoned SDK work. It is
// terminal for this session, so callers must pair it with OpenSession and a
// prepared-state relink before any later input is dispatched.
func (p *PlatformProvider) StopSession(ctx context.Context, d contracts.Device) (string, error) {
	return p.Registry.StopSession(ctx, d)
}

// OpenSession replaces a stopped runner session. The returned hello carries
// the new execution identity and current capabilities.
func (p *PlatformProvider) OpenSession(ctx context.Context, d contracts.Device) (contracts.NativeHello, error) {
	return p.Registry.OpenSession(ctx, d)
}

// DrainSession exposes the runner's session state channel so the
// orchestrator can wait out the execution slot after an attempt abandons its
// transport wait. It is a narrow pass-through: the registry owns the wire.
func (p *PlatformProvider) DrainSession(ctx context.Context, d contracts.Device) error {
	return p.Registry.DrainSession(ctx, d)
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
	if ValidateHello(qualified, d) != nil || qualified.Session.State != "idle" {
		return before, errors.New("native SDK qualification returned an invalid session")
	}
	return qualified, nil
}
