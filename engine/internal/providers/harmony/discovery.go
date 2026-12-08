package harmony

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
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
	if p.ToolFailure != nil {
		return providers.Discovery{Failures: []providers.DiscoveryFailure{{Kind: "unknown", Source: "hdc", Code: "HARMONY_HDC_UNAVAILABLE", Message: p.ToolFailure.Error()}}}, nil
	}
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
	// HDC does not scan local emulator ports the way adb does. A running
	// emulator the HDC server does not list is connected once, then listed.
	if err == nil && runtimes.err == nil {
		connected := false
		for target := range runtimes.instances {
			if _, registered := local[target]; !registered {
				connected = true
				_, _ = providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"tconn", target}, Timeout: 5 * time.Second})
			}
		}
		if connected {
			report, local, err = p.hdcInventory(ctx)
		}
	}
	if err != nil {
		return providers.Discovery{}, err
	}
	if runtimes.err != nil {
		report.Failures = append(report.Failures, providers.DiscoveryFailure{Kind: "simulator", Source: "emulator", Code: "HARMONY_SIMULATOR_INVENTORY_UNAVAILABLE", Message: runtimes.err.Error()})
	} else {
		report.Failures = append(report.Failures, runtimes.failures...)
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
			report.Failures = append(report.Failures, providers.DiscoveryFailure{Kind: d.Kind, DebugTarget: d.DebugTarget, Source: "hdc", Code: "HARMONY_IDENTITY_INVALID", Message: "HARMONY_IDENTITY_INVALID"})
			continue
		}
		// The udid proves a complete authorized HarmonyOS system, not its kind.
		// Only now can a USB serial or a remote TCP endpoint be called physical.
		if d.Kind == "unknown" {
			kind, reason := physicalTargetKind(d)
			d.Kind = kind
			if kind == "unknown" {
				report.Failures = append(report.Failures, providers.DiscoveryFailure{Kind: kind, DebugTarget: d.DebugTarget, Source: "hdc", Code: "HARMONY_TARGET_KIND_UNKNOWN", Message: reason})
			}
		}
		result = append(result, d)
	}
	report.Devices = result
	return report, nil
}

// physicalTargetKind is the single carrier rule shared by USB and Wi-Fi. An
// owned emulator listener was already classified before the udid probe; a USB
// serial or an explicitly connected non-loopback TCP endpoint is the hardware
// that remains. Anything else keeps its unknown kind with the reason why.
func physicalTargetKind(d contracts.Device) (string, string) {
	for _, carrier := range d.Presence.Carriers {
		if carrier.DebugTarget != d.DebugTarget || carrier.State != "available" {
			continue
		}
		switch carrier.Kind {
		case "usb":
			return "physical", ""
		case "network":
			if providers.WirelessNetworkAddress(d.DebugTarget) {
				return "physical", ""
			}
			return "unknown", "TCP endpoint is loopback or is not a complete network address"
		default:
			return "unknown", carrier.Kind + " carrier cannot prove physical hardware"
		}
	}
	return "unknown", "no HDC carrier was observed"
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
