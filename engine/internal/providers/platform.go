package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// PlatformProvider uses official platform tools. Unverified input stays unavailable.
type PlatformProvider struct {
	Name, Tool string
	Registry   *AgentRegistry
}

func (p *PlatformProvider) Platform() string       { return p.Name }
func (p *PlatformProvider) StudioInstance() string { return p.Registry.InstanceID }
func (p *PlatformProvider) Discover(ctx context.Context) ([]contracts.Device, error) {
	args := []string{}
	switch p.Name {
	case "android":
		args = []string{"devices", "-l"}
	case "harmony":
		args = []string{"list", "targets"}
	case "ios":
		return DiscoverIOS(ctx, p.Tool)
	default:
		return nil, errors.New("unsupported platform")
	}
	b, e := Run(ctx, Command{Tool: p.Tool, Args: args, Timeout: 10 * time.Second})
	if e != nil {
		return nil, e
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
		out = append(out, contracts.Device{PlatformIdentityRef: p.Name + ":" + id[0], DebugTarget: id[0], Platform: p.Name, Model: id[1], Epoch: "1", Readiness: readiness, Capabilities: map[string]contracts.Capability{}})
	}
	return out, nil
}
func (p *PlatformProvider) Observe(c context.Context, d contracts.Device) (RawObservation, error) {
	return p.Registry.Observe(c, d)
}
func (p *PlatformProvider) ProbeControl(ctx context.Context, d contracts.Device) error {
	if p.Registry == nil {
		return errors.New("NATIVE_TRANSPORT_NOT_PREPARED")
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return err
	}
	var hello contracts.NativeHello
	if err = agent.Call(ctx, "hello", map[string]any{"deviceId": d.DeviceID}, &hello); err != nil {
		return err
	}
	if hello.ProtocolVersion != contracts.ProtocolVersion || hello.SchemaHash != contracts.SchemaHash || hello.SourceHash != contracts.NativeSourceHashes[d.Platform] || hello.Device.DeviceID != d.DeviceID || hello.Device.ProviderInstance != d.ProviderInstance || hello.Device.JournalInstanceID != d.JournalInstanceID || hello.Device.ControllerBinding != d.ControllerBinding || hello.Device.Epoch != d.Epoch {
		return errors.New("NATIVE_CONTROL_IDENTITY_CHANGED")
	}
	proof, err := p.Registry.Journal(ctx, d)
	if err != nil {
		return err
	}
	return contracts.ValidateJournal(proof, d)
}
func (p *PlatformProvider) Input(c context.Context, d contracts.Device, n contracts.NativeCommand) (contracts.Receipt, error) {
	return p.Registry.Input(c, d, n)
}
func (p *PlatformProvider) Fence(c context.Context, d contracts.Device, e string) (contracts.JournalProof, error) {
	return p.Registry.Fence(c, d, e)
}
func (p *PlatformProvider) Journal(c context.Context, d contracts.Device) (contracts.JournalProof, error) {
	return p.Registry.Journal(c, d)
}
func (p *PlatformProvider) Reset(context.Context, contracts.Device, ResetRequest) (string, error) {
	return "", errors.New("RESET_GATE_NOT_VERIFIED")
}
func (p *PlatformProvider) Boot(ctx context.Context, d contracts.Device) (string, error) {
	if p.Name != "android" {
		return "", errors.New("BOOT_IDENTITY_GATE_NOT_VERIFIED")
	}
	id := DebugTarget(d)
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

func (p *PlatformProvider) Reattach(ctx context.Context, d contracts.Device, binding map[string]any) (contracts.Device, error) {
	endpoint, _ := binding["endpoint"].(string)
	reference, _ := binding["clientBundleRef"].(string)
	if endpoint == "" || reference == "" {
		return d, errors.New("NATIVE_BINDING_RECORD_REQUIRED")
	}
	raw, e := p.Registry.Keys.Get("native/" + reference)
	if e != nil {
		return d, e
	}
	var client ClientBundle
	if e = json.Unmarshal(raw, &client); e != nil {
		return d, e
	}
	agent, e := NewAgent(endpoint, []byte(client.CA), []byte(client.Certificate), []byte(client.PrivateKey), client.ServerName)
	if e != nil {
		return d, e
	}
	var hello contracts.NativeHello
	if e = agent.Call(ctx, "hello", map[string]any{"deviceId": d.DeviceID}, &hello); e != nil {
		return d, e
	}
	if hello.ProtocolVersion != contracts.ProtocolVersion || hello.SchemaHash != contracts.SchemaHash || hello.SourceHash != contracts.NativeSourceHashes[p.Name] || hello.Device.DeviceID != d.DeviceID || hello.Device.ProviderInstance != d.ProviderInstance || hello.Device.JournalInstanceID != d.JournalInstanceID || hello.Device.ControllerBinding != d.ControllerBinding {
		return d, errors.New("EXISTING_NATIVE_INSTANCE_NOT_VERIFIED")
	}
	if e = p.Registry.Bind(d, agent); e != nil {
		return d, e
	}
	d.Readiness["program"] = contracts.Readiness{Status: "ready", Basis: "same native instance and pinned TLS reattached without restarting Runner", CheckedAt: store.Now()}
	return d, nil
}
