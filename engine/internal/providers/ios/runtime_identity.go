package ios

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
)

// A Simulator shares the Mac kernel, but its runtime is rooted in its own
// launchd_sim. Identify that lifetime rather than the Runner or the Mac boot.
func (p *Provider) simulatorBoot(ctx context.Context, d contracts.Device) (string, error) {
	udid, simulator, err := iosTarget(d)
	if err != nil || !simulator {
		return "", errors.New("IOS_SIMULATOR_TARGET_REQUIRED")
	}
	hostBoot, err := providers.ReadHostRuntimeBoot()
	if err != nil || !coreDeviceUUID.MatchString(hostBoot) {
		return "", errors.New("IOS_SIMULATOR_HOST_BOOT_UNCONFIRMED")
	}
	readManager := func() (providers.RuntimeProcessIdentity, error) {
		raw, err := p.simulator(ctx, d, "spawn", "launchctl", "managerpid")
		pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || parseErr != nil || pid <= 1 {
			return providers.RuntimeProcessIdentity{}, errors.New("IOS_SIMULATOR_BOOT_MANAGER_UNCONFIRMED")
		}
		process, exists, err := providers.ReadRuntimeProcess(pid)
		if err != nil || !exists || process.Seconds == 0 || process.Microseconds >= 1_000_000 || !filepath.IsAbs(process.Executable) || !strings.HasSuffix(process.Executable, "/Contents/Resources/RuntimeRoot/sbin/launchd_sim") {
			return providers.RuntimeProcessIdentity{}, errors.New("IOS_SIMULATOR_BOOT_PROCESS_UNCONFIRMED")
		}
		return process, nil
	}
	before, err := readManager()
	if err != nil {
		return "", err
	}
	after, err := readManager()
	if err != nil || before != after {
		return "", errors.New("IOS_SIMULATOR_BOOT_CHANGED_DURING_READ")
	}
	currentHostBoot, err := providers.ReadHostRuntimeBoot()
	if err != nil || currentHostBoot != hostBoot {
		return "", errors.New("IOS_SIMULATOR_HOST_BOOT_CHANGED_DURING_READ")
	}
	raw, err := json.Marshal(struct {
		Simulator string
		HostBoot  string
		Manager   providers.RuntimeProcessIdentity
	}{udid, strings.ToLower(hostBoot), before})
	if err != nil {
		return "", err
	}
	return "ios-simulator-boot:" + digest.Hash(raw), nil
}

func (p *Provider) runtimeBoot(ctx context.Context, d contracts.Device, hello contracts.NativeHello) (providers.RuntimeBootIdentity, error) {
	_, simulator, err := iosTarget(d)
	if err != nil {
		return providers.RuntimeBootIdentity{}, err
	}
	if simulator {
		value, err := p.simulatorBoot(ctx, d)
		return providers.RuntimeBootIdentity{Value: value, Source: "CoreSimulator launchctl managerpid and launchd_sim libproc PID/start/executable, scoped to simulator UDID and host boot"}, err
	}
	// iOS apps cannot read a kernel boot UUID. The Runner instead declares a
	// narrower process lifetime: reconnect/session-open keep it, while process
	// replacement or a device restart invalidates all bindings using it.
	const prefix = "ios-native-process:"
	value := hello.BootIdentity
	generation, namespaced := strings.CutPrefix(value, prefix)
	if !namespaced || !coreDeviceUUID.MatchString(generation) {
		return providers.RuntimeBootIdentity{}, errors.New("IOS_PHYSICAL_NATIVE_PROCESS_GENERATION_UNCONFIRMED")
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
	if err := providers.ValidateHello(hello, d); err != nil {
		return "", err
	}
	proof, err := p.runtimeBoot(ctx, d, hello)
	return proof.Value, err
}
