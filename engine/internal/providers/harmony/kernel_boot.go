package harmony

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
)

// A fenced device cannot admit the preparation's serve runner, but the public
// bootCount is maintained by system startup and readable by any application
// process. The aa test channel can launch the probe_boot one-shot without
// executing a test input or opening a control connection: the process prints
// the system boot fact and exits. Reading it twice on one pinned hardware
// carrier proves the kernel generation did not change during observation.
var bootProbeOutput = regexp.MustCompile(`(?m)^VILOX_BOOT_PROBE prepare_[a-f0-9]{32} (harmony-boot-count:[0-9]+)\r?$`)

func (p *Provider) bootProbeArgs() []string {
	// The runner validates its preparation argument shape. This observation
	// belongs to the device, not to a preparation: use a fixed well-formed
	// identity so a compromised producer cannot select an existing owner.
	return []string{"aa", "test", "-b", "dev.vilox.mobile", "-m", "entry_test",
		"-s", "unittest", "OpenHarmonyTestRunner",
		"-s", "vilox_action", "probe_boot",
		"-s", extensionRunnerPreparationKey, "prepare_00000000000000000000000000000000"}
}

func (p *Provider) observeBootOnce(ctx context.Context, carrier contracts.Device) (string, error) {
	args := p.bootProbeArgs()
	words := make([]string, len(args))
	for i, v := range args {
		words[i] = word(v)
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", carrier.DebugTarget, "shell", strings.Join(words, " ")}, Timeout: 2 * time.Minute})
	if err != nil {
		return "", err
	}
	matches := bootProbeOutput.FindAllStringSubmatch(string(raw), -1)
	if len(matches) != 1 {
		return "", errors.New("HARMONY_BOOT_PROBE_OUTPUT_UNCONFIRMED")
	}
	boot := matches[0][1]
	if !validBootIdentity(boot) {
		return "", errors.New("HARMONY_BOOT_PROBE_IDENTITY_INVALID")
	}
	return boot, nil
}

// Cleanup observes one current official carrier, with the same hardware and
// kernel boot pinned around the read. It grants no mutation on that new boot.
func (p *Provider) ObserveKernelBoot(ctx context.Context, d contracts.Device) (lifecycle.KernelBootObservation, error) {
	var observation lifecycle.KernelBootObservation
	if d.Platform != "harmony" {
		return observation, errors.New("HARMONY_KERNEL_BOOT_DEVICE_REQUIRED")
	}
	selected, err := p.ResolvePreparationCarrier(ctx, d)
	if err != nil {
		return observation, err
	}
	before, err := p.observeBootOnce(ctx, selected)
	if err != nil {
		return observation, err
	}
	if err = p.verifyDeviceIdentity(ctx, selected); err != nil {
		return observation, err
	}
	after, err := p.observeBootOnce(ctx, selected)
	if err != nil || after != before {
		return observation, errors.Join(errors.New("HARMONY_BOOT_OBSERVATION_CHANGED"), err)
	}
	if err = p.verifyDeviceIdentity(ctx, selected); err != nil {
		return observation, err
	}
	return lifecycle.KernelBootObservation{PlatformIdentityRef: d.PlatformIdentityRef, RuntimeKind: d.Kind, DebugTarget: selected.DebugTarget, CarrierID: selected.DebugTarget, Before: before, After: after}, nil
}
