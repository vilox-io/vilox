package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var hardwareSerial = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var bootUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

const simulatorIdentityPrefix = "android:simulator:"

func validAVDPath(path string) bool {
	return filepath.IsAbs(path) && path != string(filepath.Separator) && filepath.Clean(path) == path && strings.TrimSpace(path) == path && !strings.ContainsAny(path, "\x00\t\r\n")
}

func parseAVDPath(raw []byte) (string, error) {
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n"), "\n")
	if len(lines) != 2 || lines[1] != "OK" || !validAVDPath(lines[0]) {
		return "", errors.New("ANDROID_AVD_INSTANCE_PATH_UNCONFIRMED")
	}
	return lines[0], nil
}

func identityKind(identity string) (string, error) {
	if path, simulator := strings.CutPrefix(identity, simulatorIdentityPrefix); simulator {
		if validAVDPath(path) {
			return "simulator", nil
		}
	} else if serial, android := strings.CutPrefix(identity, "android:"); android && hardwareSerial.MatchString(serial) && !unknownSerial(serial) {
		return "physical", nil
	}
	return "", errors.New("ANDROID_PLATFORM_IDENTITY_INVALID")
}

func unknownSerial(serial string) bool {
	return strings.EqualFold(serial, "unknown") || strings.EqualFold(serial, "null") || strings.EqualFold(serial, "none")
}

// Probe the selected carrier or pinned ADB transport. Emulator image serials
// are shared across AVDs; only the official instance path identifies an AVD.
func (p *Provider) runtimeIdentity(ctx context.Context, selector, target string) (string, string, error) {
	if (selector != "-s" && selector != "-t") || target == "" || strings.ContainsAny(target, " \t\r\n") {
		return "", "", errors.New("ANDROID_EXPLICIT_DEBUG_TARGET_REQUIRED")
	}
	run := func(args ...string) ([]byte, error) {
		return providers.Run(ctx, providers.Command{Tool: p.Tool, Args: append([]string{selector, target}, args...), Timeout: 5 * time.Second})
	}
	property := func(key string) ([]byte, error) { return run("shell", shellWord("getprop")+" "+shellWord(key)) }
	qemu, err := property("ro.kernel.qemu")
	if err != nil {
		return "", "", &providers.CodedCause{Code: "ANDROID_RUNTIME_KIND_UNCONFIRMED", Cause: err}
	}
	switch strings.TrimSpace(string(qemu)) {
	case "1":
		var raw []byte
		if selector == "-t" {
			raw, err = p.pinnedAVDPath(ctx, target)
		} else {
			raw, err = run("emu", "avd", "path")
		}
		if err != nil {
			return "", "", &providers.CodedCause{Code: "ANDROID_AVD_INSTANCE_PATH_UNCONFIRMED", Cause: err}
		}
		path, err := parseAVDPath(raw)
		if err != nil {
			return "", "", err
		}
		return simulatorIdentityPrefix + path, "simulator", nil
	case "0", "":
		raw, err := property("ro.serialno")
		if err != nil {
			return "", "", &providers.CodedCause{Code: "ANDROID_HARDWARE_SERIAL_UNCONFIRMED", Cause: err}
		}
		serial := strings.TrimSpace(string(raw))
		if !hardwareSerial.MatchString(serial) || unknownSerial(serial) {
			return "", "", errors.New("ANDROID_HARDWARE_SERIAL_UNCONFIRMED")
		}
		return "android:" + serial, "physical", nil
	default:
		return "", "", errors.New("ANDROID_RUNTIME_KIND_UNCONFIRMED")
	}
}

// Discovery separates physical hardware from simulator instances. An endpoint
// is only a carrier and never substitutes for either stable identity.
func (p *Provider) Discover(ctx context.Context, selected ...contracts.Device) (providers.Discovery, error) {
	report, err := p.PlatformProvider.Discover(ctx)
	if err != nil {
		return providers.Discovery{}, err
	}
	// Scoped observers verify only their recorded carriers. An unrelated ADB
	// target must not consume the selected device's identity/ABI budget.
	targets := map[string]map[string]bool{}
	for _, device := range selected {
		carriers := append([]contracts.DeviceCarrier{{DebugTarget: device.DebugTarget}}, device.Presence.Carriers...)
		for _, carrier := range carriers {
			if carrier.DebugTarget == "" {
				continue
			}
			if targets[carrier.DebugTarget] == nil {
				targets[carrier.DebugTarget] = map[string]bool{}
			}
			targets[carrier.DebugTarget][device.PlatformIdentityRef] = true
		}
	}
	// Keep each carrier's result within the same discovery deadline. An
	// unresponsive guest must not use up the budget of healthy siblings.
	type observation struct {
		device  contracts.Device
		failure string
	}
	results := make([]observation, len(report.Devices))
	var probes sync.WaitGroup
	for i, d := range report.Devices {
		if len(selected) != 0 && targets[d.DebugTarget] == nil {
			continue
		}
		probes.Go(func() {
			device, failure := p.discoverCarrier(ctx, d)
			if failure == "" && len(selected) != 0 && !targets[d.DebugTarget][device.PlatformIdentityRef] {
				failure = "ANDROID_SELECTED_IDENTITY_CHANGED"
			}
			results[i] = observation{device: device, failure: failure}
		})
	}
	probes.Wait()
	verified := []contracts.Device{}
	found := map[string]bool{}
	for i, result := range results {
		if result.failure != "" {
			d := report.Devices[i]
			report.Failures = append(report.Failures, providers.DiscoveryFailure{Kind: d.Kind, DebugTarget: d.DebugTarget, Code: result.failure})
		} else if d := result.device; d.PlatformIdentityRef != "" {
			verified = append(verified, d)
			found[d.PlatformIdentityRef] = true
		}
	}
	// Unprobed aliases cannot establish canonical hardware absence. Preserve
	// uncertainty when none of a selected identity's recorded carriers verifies.
	for _, device := range selected {
		if !found[device.PlatformIdentityRef] {
			report.Failures = append(report.Failures, providers.DiscoveryFailure{Kind: device.Kind, DebugTarget: device.DebugTarget, Code: "ANDROID_SELECTED_IDENTITY_UNCONFIRMED"})
		}
	}
	report.Devices = verified
	return report, nil
}

func (p *Provider) discoverCarrier(ctx context.Context, d contracts.Device) (contracts.Device, string) {
	if d.Readiness["debug"].Status == "needs_setup" && !emulatorCarrier.MatchString(d.DebugTarget) {
		return d, "ANDROID_DEBUG_TARGET_NOT_READY"
	}
	if emulatorCarrier.MatchString(d.DebugTarget) {
		// The host console can identify the AVD even if the guest cannot run
		// a shell command. The alias alone supplies no identity evidence.
		out, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-s", d.DebugTarget, "emu", "avd", "path"}})
		if err != nil {
			return d, androidDiscoveryFailure(err, "ANDROID_AVD_INSTANCE_PATH_UNCONFIRMED")
		}
		path, err := parseAVDPath(out)
		if err != nil {
			return d, "ANDROID_AVD_INSTANCE_PATH_UNCONFIRMED"
		}
		d.PlatformIdentityRef, d.Kind = simulatorIdentityPrefix+path, "simulator"
		d.Presence.Basis = "Android emulator console confirmed the AVD instance path"
	} else {
		identity, kind, err := p.runtimeIdentity(ctx, "-s", d.DebugTarget)
		if err != nil {
			return d, androidDiscoveryFailure(err, providers.FailureCodes(err)[0])
		}
		d.PlatformIdentityRef, d.Kind = identity, kind
	}
	if d.Readiness["debug"].Status == "needs_setup" {
		d.Readiness["debug"] = contracts.Readiness{Status: "unavailable", Basis: "ANDROID_DEBUG_TARGET_NOT_READY"}
		return d, ""
	}
	abis, err := p.shell(ctx, d, []string{"getprop", "ro.product.cpu.abilist"})
	if err != nil {
		d.Readiness["debug"] = contracts.Readiness{Status: "unavailable", Basis: androidDiscoveryFailure(err, "ANDROID_DEBUG_COMMAND_FAILED")}
		return d, ""
	}
	d.Architectures = androidABIs(string(abis))
	d.Readiness["debug"] = contracts.Readiness{Status: "ready", Basis: "ADB shell responded on the observed carrier"}
	return d, ""
}

func androidDiscoveryFailure(err error, fallback string) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "ANDROID_DEBUG_COMMAND_TIMEOUT"
	}
	return fallback
}

func (p *Provider) verifyDeviceIdentity(ctx context.Context, d contracts.Device) error {
	kind, err := identityKind(d.PlatformIdentityRef)
	if err != nil || d.Platform != "android" || d.Kind != kind {
		return errors.New("ANDROID_CANONICAL_DEVICE_REQUIRED")
	}
	identity, observedKind, err := p.runtimeIdentity(ctx, "-s", d.DebugTarget)
	if err != nil {
		return &providers.CodedCause{Code: "ANDROID_DEBUG_CARRIER_IDENTITY_UNCONFIRMED", Cause: err}
	}
	if identity != d.PlatformIdentityRef || observedKind != kind {
		return errors.New("ANDROID_DEBUG_CARRIER_IDENTITY_CHANGED")
	}
	return nil
}

func (p *Provider) Boot(ctx context.Context, d contracts.Device) (string, error) {
	if err := p.verifyDeviceIdentity(ctx, d); err != nil {
		return "", err
	}
	out, err := p.shell(ctx, d, []string{"cat", "/proc/sys/kernel/random/boot_id"})
	boot := strings.ToLower(strings.TrimSpace(string(out)))
	if err != nil || !bootUUID.MatchString(boot) {
		return "", errors.New("ANDROID_BOOT_IDENTITY_UNCONFIRMED")
	}
	return boot, nil
}

// Cleanup observes one current official carrier, with the same hardware and
// kernel boot pinned around the read. It grants no mutation on that new boot.
func (p *Provider) ObserveKernelBoot(ctx context.Context, d contracts.Device) (lifecycle.KernelBootObservation, error) {
	var observation lifecycle.KernelBootObservation
	transport, err := p.pinLifecycleTransport(ctx, d)
	if err != nil {
		return observation, err
	}
	before, err := transportBoot(ctx, transport)
	if err != nil {
		return observation, err
	}
	transport.boot = before
	if err = transport.verify(ctx); err != nil {
		return observation, err
	}
	after, err := transportBoot(ctx, transport)
	if err != nil || after != before {
		return observation, errors.Join(errors.New("ANDROID_BOOT_OBSERVATION_CHANGED"), err)
	}
	if err = transport.verify(ctx); err != nil {
		return observation, err
	}
	return lifecycle.KernelBootObservation{PlatformIdentityRef: transport.identity, RuntimeKind: d.Kind, DebugTarget: transport.target, CarrierID: transport.id, Before: before, After: after}, nil
}

func (p *Provider) verifyPreparationIdentity(ctx context.Context, r contracts.PreparationRecord) error {
	_, err := p.verifiedPreparationTransport(ctx, r)
	return err
}

func androidABIs(raw string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, abi := range strings.Split(strings.TrimSpace(raw), ",") {
		switch abi {
		case "arm64-v8a", "armeabi-v7a", "armeabi", "x86", "x86_64", "riscv64":
			if !seen[abi] {
				out = append(out, abi)
				seen[abi] = true
			}
		}
	}
	return out
}
