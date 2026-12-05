package ios

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// A Simulator shares the Mac kernel, but its runtime is rooted in its own
// launchd_sim. Identify that lifetime rather than the Runner or the Mac boot.
func (p *Provider) simulatorBoot(ctx context.Context, d contracts.Device) (string, error) {
	udid, simulator, err := iosTarget(d)
	if err != nil || !simulator {
		return "", errors.New("IOS_SIMULATOR_TARGET_REQUIRED")
	}
	managerpid, err := p.simulator(ctx, d, "spawn", "launchctl", "managerpid")
	pid, parseErr := strconv.Atoi(strings.TrimSpace(string(managerpid)))
	if err != nil || parseErr != nil || pid <= 1 {
		return "", errors.New("iOS simulator boot manager unavailable")
	}
	manager, exists, err := providers.ReadRuntimeProcess(pid)
	if err != nil || !exists || manager.Seconds == 0 || manager.Microseconds >= 1_000_000 || !filepath.IsAbs(manager.Executable) || !strings.HasSuffix(manager.Executable, "/Contents/Resources/RuntimeRoot/sbin/launchd_sim") {
		return "", errors.New("iOS simulator boot process unavailable")
	}
	return "ios-simulator-boot:" + udid + ":" + strconv.Itoa(manager.PID) + ":" + strconv.FormatUint(manager.Seconds, 10) + ":" + strconv.FormatUint(manager.Microseconds, 10), nil
}

func (p *Provider) runtimeBoot(ctx context.Context, d contracts.Device, hello contracts.NativeHello) (providers.RuntimeBootIdentity, error) {
	_, simulator, err := iosTarget(d)
	if err != nil {
		return providers.RuntimeBootIdentity{}, err
	}
	if simulator {
		value, err := p.simulatorBoot(ctx, d)
		return providers.RuntimeBootIdentity{Value: value, Source: "CoreSimulator launchctl managerpid and launchd_sim libproc PID/start, scoped to simulator UDID"}, err
	}
	// iOS apps cannot read a kernel boot UUID. The Runner instead declares a
	// narrower process lifetime: reconnect/session-open keep it, while process
	// replacement or a device restart invalidates all bindings using it.
	const prefix = "ios-native-process:"
	value := hello.BootIdentity
	generation, namespaced := strings.CutPrefix(value, prefix)
	if !namespaced || !coreDeviceUUID.MatchString(generation) {
		return providers.RuntimeBootIdentity{}, errors.New("invalid iOS native process generation")
	}
	return providers.RuntimeBootIdentity{Value: value, Source: "physical iOS native hello: native Runner process generation; changes on process replacement or device restart, not a kernel boot UUID"}, nil
}

func (p *Provider) Boot(ctx context.Context, d contracts.Device) (string, error) {
	_, simulator, err := iosTarget(d)
	if err != nil {
		return "", err
	}
	if simulator {
		return p.simulatorBoot(ctx, d)
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return "", err
	}
	var hello contracts.NativeHello
	if err := agent.Call(ctx, "hello", map[string]any{"deviceId": d.DeviceID}, &hello); err != nil {
		return "", err
	}
	proof, err := p.runtimeBoot(ctx, d, hello)
	return proof.Value, err
}
