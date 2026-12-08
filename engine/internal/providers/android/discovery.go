package android

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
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
		return "", errors.New("invalid Android AVD instance path")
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
		return "", "", &providers.CodedCause{Code: "ANDROID_RUNTIME_KIND_UNAVAILABLE", Cause: err}
	}
	switch strings.TrimSpace(string(qemu)) {
	case "1":
		var raw []byte
		if selector == "-t" {
			raw, err = p.pinnedAVDPath(ctx, target)
		} else {
			raw, err = p.emulatorConsole(ctx, target, 5*time.Second, "emu", "avd", "path")
		}
		if err != nil {
			return "", "", &providers.CodedCause{Code: "ANDROID_AVD_INSTANCE_PATH_UNAVAILABLE", Cause: err}
		}
		path, err := parseAVDPath(raw)
		if err != nil {
			return "", "", err
		}
		return simulatorIdentityPrefix + path, "simulator", nil
	case "0", "":
		raw, err := property("ro.serialno")
		if err != nil {
			return "", "", &providers.CodedCause{Code: "ANDROID_HARDWARE_SERIAL_UNAVAILABLE", Cause: err}
		}
		serial := strings.TrimSpace(string(raw))
		if !hardwareSerial.MatchString(serial) || unknownSerial(serial) {
			return "", "", errors.New("invalid Android hardware serial")
		}
		return "android:" + serial, "physical", nil
	default:
		return "", "", errors.New("invalid Android runtime kind")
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
		code    string
		message string
	}
	results := make([]observation, len(report.Devices))
	var probes sync.WaitGroup
	for i, d := range report.Devices {
		if len(selected) != 0 && targets[d.DebugTarget] == nil {
			continue
		}
		probes.Go(func() {
			device, code, message := p.discoverCarrier(ctx, d)
			results[i] = observation{device: device, code: code, message: message}
		})
	}
	probes.Wait()
	verified := []contracts.Device{}
	found := map[string]bool{}
	for i, result := range results {
		if result.code != "" {
			d := report.Devices[i]
			report.Failures = append(report.Failures, providers.DiscoveryFailure{Kind: d.Kind, DebugTarget: d.DebugTarget, Source: "adb", Code: result.code, Message: result.message})
		} else if d := result.device; d.PlatformIdentityRef != "" {
			verified = append(verified, d)
			found[d.PlatformIdentityRef] = true
		}
	}
	// Unprobed aliases cannot establish canonical hardware absence. Preserve
	// uncertainty when none of a selected identity's recorded carriers verifies.
	for _, device := range selected {
		if !found[device.PlatformIdentityRef] {
			report.Failures = append(report.Failures, providers.DiscoveryFailure{Kind: device.Kind, DebugTarget: device.DebugTarget, Source: "adb", Code: "ANDROID_SELECTED_IDENTITY_UNAVAILABLE", Message: "ANDROID_SELECTED_IDENTITY_UNAVAILABLE"})
		}
	}
	report.Devices = verified
	return report, nil
}

func (p *Provider) discoverCarrier(ctx context.Context, d contracts.Device) (contracts.Device, string, string) {
	if d.Readiness["debug"].Status == "needs_setup" {
		return d, "ANDROID_DEBUG_TARGET_NOT_READY", p.targetState(ctx, d.DebugTarget)
	}
	if emulatorCarrier.MatchString(d.DebugTarget) {
		// The host console can identify the AVD even if the guest cannot run
		// a shell command. The alias alone supplies no identity evidence.
		out, err := p.emulatorConsole(ctx, d.DebugTarget, 0, "emu", "avd", "path")
		if err != nil {
			return d, androidDiscoveryFailure(err, "ANDROID_AVD_INSTANCE_PATH_UNAVAILABLE"), discoveryFailureMessage(err)
		}
		path, err := parseAVDPath(out)
		if err != nil {
			return d, "ANDROID_AVD_INSTANCE_PATH_UNAVAILABLE", err.Error()
		}
		d.PlatformIdentityRef, d.Kind = simulatorIdentityPrefix+path, "simulator"
		d.Presence.Basis = "Android emulator console confirmed the AVD instance path"
	} else {
		identity, kind, err := p.runtimeIdentity(ctx, "-s", d.DebugTarget)
		if err != nil {
			return d, androidDiscoveryFailure(err, providers.FailureCodes(err)[0]), discoveryFailureMessage(err)
		}
		d.PlatformIdentityRef, d.Kind = identity, kind
	}
	abis, err := p.shell(ctx, d, []string{"getprop", "ro.product.cpu.abilist"})
	if err != nil {
		d.Readiness["debug"] = contracts.Readiness{Status: "unavailable", Basis: androidDiscoveryFailure(err, "ANDROID_DEBUG_COMMAND_FAILED")}
		return d, "", ""
	}
	d.Architectures = androidABIs(string(abis))
	d.Readiness["debug"] = contracts.Readiness{Status: "ready", Basis: "ADB shell responded on the observed carrier"}
	return d, "", ""
}

func androidDiscoveryFailure(err error, fallback string) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "ANDROID_DEBUG_COMMAND_TIMEOUT"
	}
	return fallback
}

// targetState reports what ADB currently says about an inventory target that
// cannot execute shell commands. This is a transport-state query, not an
// emulator console command, and is the only reason discovery knows whether the
// target is offline, unauthorized or already usable again.
func (p *Provider) targetState(ctx context.Context, target string) string {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-s", target, "get-state"}, Timeout: 5 * time.Second})
	if err != nil {
		return "ADB target state unavailable: " + discoveryFailureMessage(err)
	}
	state := strings.TrimSpace(string(raw))
	if state == "" {
		return "ADB reported no target state"
	}
	return "ADB target state " + state
}

// discoveryFailureMessage keeps the platform's own explanation instead of
// repeating the stable code. Command stderr carries connection refusals and
// missing-target errors that the code alone would hide.
func discoveryFailureMessage(err error) string {
	var failure *providers.CommandError
	if !errors.As(err, &failure) {
		return err.Error()
	}
	detail := strings.TrimSpace(string(failure.Stderr))
	if detail == "" {
		detail = strings.TrimSpace(string(failure.Stdout))
	}
	if detail == "" {
		return err.Error()
	}
	detail = strings.Join(strings.Fields(detail), " ")
	if runes := []rune(detail); len(runes) > 512 {
		detail = string(runes[:512]) + "…"
	}
	return detail
}

func (p *Provider) Boot(ctx context.Context, d contracts.Device) (string, error) {
	out, err := p.shell(ctx, d, []string{"cat", "/proc/sys/kernel/random/boot_id"})
	boot := strings.ToLower(strings.TrimSpace(string(out)))
	if err != nil {
		return "", err
	}
	if !bootUUID.MatchString(boot) {
		return "", errors.New("invalid Android boot identity")
	}
	return boot, nil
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
