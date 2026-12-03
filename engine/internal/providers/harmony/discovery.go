package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"
)

var hardwareUDID = regexp.MustCompile(`(?m)^([A-Fa-f0-9]{64})\r?$`)

func (p *Provider) hardwareIdentity(ctx context.Context, d contracts.Device) (string, error) {
	out, err := p.shell(ctx, d, []string{"bm", "get", "--udid"})
	if err != nil {
		return "", err
	}
	return hardwareIdentityFromOutput(out)
}

func hardwareIdentityFromOutput(out []byte) (string, error) {
	matches := hardwareUDID.FindAllStringSubmatch(string(out), -1)
	if len(matches) != 1 {
		return "", errors.New("HARMONY_UDID_INVALID")
	}
	return strings.ToUpper(matches[0][1]), nil
}

// HDC connect keys and TCP endpoints identify a carrier, not hardware. The
// canonical identity is shared by its USB and explicitly connected Wi-Fi aliases.
func (p *Provider) Discover(ctx context.Context, selected ...contracts.Device) (providers.Discovery, error) {
	type inventoryResult struct {
		instances map[string]emulatorRuntime
		failures  []providers.DiscoveryFailure
		err       error
	}
	inventory := make(chan inventoryResult, 1)
	go func() {
		instances, failures, err := p.simulatorInventory(ctx)
		inventory <- inventoryResult{instances, failures, err}
	}()
	report, local, err := p.hdcInventory(ctx)
	runtimes := <-inventory
	// A restarted HDC server may have forgotten a running emulator. Recover
	// missing targets and use the verbose inventory as the connection receipt.
	for attempt := 0; runtimes.err == nil && attempt < 2 && ctx.Err() == nil; attempt++ {
		reconnect := false
		for target := range runtimes.instances {
			if _, registered := local[target]; !registered {
				reconnect = true
				_, _ = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"tconn", target}, Timeout: 5 * time.Second})
			}
		}
		if !reconnect {
			break
		}
		report, local, err = p.hdcInventory(ctx)
	}
	if err != nil {
		return providers.Discovery{}, err
	}
	report.CompletedKinds = []string{"physical", "unknown"}
	if runtimes.err != nil {
		report.Failures = append(report.Failures, providers.DiscoveryFailure{Kind: "simulator", Code: "HARMONY_SIMULATOR_INVENTORY_UNCONFIRMED"})
	} else {
		report.Failures = append(report.Failures, runtimes.failures...)
		if len(runtimes.failures) == 0 {
			report.CompletedKinds = append(report.CompletedKinds, "simulator")
		}
	}
	identified := make([]contracts.Device, len(report.Devices))
	failed := make([]bool, len(report.Devices))
	var probes sync.WaitGroup
	slots := make(chan struct{}, 8)
	for index, d := range report.Devices {
		if runtime, ok := runtimes.instances[d.DebugTarget]; ok && local[d.DebugTarget] {
			d.Kind = "simulator"
			if emulatorArchitecture.MatchString(runtime.Architecture) {
				d.Architectures = []string{runtime.Architecture}
			}
		}
		// Read independent targets concurrently under the caller's discovery
		// deadline. One unresponsive carrier must not consume its neighbor's
		// chance to establish a canonical identity.
		identified[index] = d
		probes.Add(1)
		go func(index int, d contracts.Device) {
			defer probes.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				failed[index] = true
				return
			}
			udid, err := p.hardwareIdentity(ctx, d)
			if err != nil {
				failed[index] = true
				return
			}
			d.PlatformIdentityRef = "harmony:" + udid
			identified[index] = d
		}(index, d)
	}
	probes.Wait()
	result := make([]contracts.Device, 0, len(identified))
	for index, d := range identified {
		if failed[index] {
			report.Failures = append(report.Failures, providers.DiscoveryFailure{Kind: d.Kind, DebugTarget: d.DebugTarget, Code: "HARMONY_IDENTITY_INVALID"})
		} else {
			result = append(result, d)
		}
	}
	report.Devices = result
	return report, nil
}

// Read the same public system-startup fact used by preparation's native hello.
// Shell procfs access is not an authority to invent another boot identity.
func (p *Provider) Boot(ctx context.Context, d contracts.Device) (string, error) {
	return p.bootFromNative(ctx, d)
}

func validateDeviceIdentity(d contracts.Device) error {
	expected := strings.TrimPrefix(d.PlatformIdentityRef, "harmony:")
	if d.Platform != "harmony" || d.PlatformIdentityRef != "harmony:"+expected || !hardwareUDID.MatchString(expected) {
		return errors.New("HARMONY_CANONICAL_DEVICE_REQUIRED")
	}
	return nil
}

// Inventory aliases are carriers, never source identities. Keep a qualified
// pinned carrier; otherwise require exactly one current alias of this hardware.
// In particular, HDC's Unknown/Unauthorized rows are not connected candidates.
func (p *Provider) ResolvePreparationCarrier(ctx context.Context, d contracts.Device) (contracts.Device, error) {
	if err := validateDeviceIdentity(d); err != nil {
		return d, err
	}
	report, err := p.Discover(ctx, d)
	if err != nil {
		return d, err
	}
	var candidates []contracts.Device
	for _, found := range report.Devices {
		if found.Platform == d.Platform && found.PlatformIdentityRef == d.PlatformIdentityRef {
			candidates = append(candidates, found)
		}
	}
	for _, found := range candidates {
		if found.DebugTarget == d.DebugTarget {
			return d, nil
		}
	}
	if len(candidates) != 1 {
		return d, errors.New("HARMONY_CURRENT_CARRIER_REQUIRED")
	}
	selected := d
	selected.DebugTarget = candidates[0].DebugTarget
	return selected, nil
}
