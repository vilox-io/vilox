package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A network address can be reassigned to another phone between adb calls.
// Lifecycle commands select one observed ADB transport and never fall back to
// the address. Native RPC ownership is carried by the execution session.
type lifecycleTransport struct {
	provider *Provider
	id       string
	target   string
	identity string
	boot     string
}

func (p *Provider) pinLifecycleTransport(ctx context.Context, d contracts.Device) (*lifecycleTransport, error) {
	return p.pinTransport(ctx, d, "")
}

// Tool inputs belong to the prepared executor's user, even if the foreground
// Android user changes. A current-user read cannot supply a missing binding.
func (p *Provider) preparedAndroidUser(ctx context.Context, d contracts.Device) (string, error) {
	if d.Platform != "android" || d.DeviceID == "" || d.PreparationID == "" || d.SessionID == "" || d.ConnectionGeneration == "" {
		return "", errors.New("ANDROID_PREPARATION_USER_BINDING_REQUIRED")
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return "", err
	}
	if agent.ConnectionGeneration() != d.ConnectionGeneration {
		return "", providers.ErrNativeControlIdentityChanged
	}
	user := agent.AndroidUserID
	number, err := strconv.ParseUint(user, 10, 32)
	if err != nil || strconv.FormatUint(number, 10) != user {
		return "", errors.New("ANDROID_PREPARATION_USER_BINDING_REQUIRED")
	}
	var status contracts.NativeExecutionStatus
	if err := agent.Call(ctx, "session/status", contracts.NativeSessionRequest{SessionID: d.SessionID}, &status); err != nil {
		return "", err
	}
	if status.SessionID != d.SessionID {
		return "", providers.ErrNativeControlIdentityChanged
	}
	return user, nil
}

// A boot guard is used only by explicit installer/route transactions. Ordinary
// execution and reconnection bind stable hardware, never the phone boot cycle.
func (p *Provider) pinTransport(ctx context.Context, d contracts.Device, expectedBoot string) (*lifecycleTransport, error) {
	return p.selectHardwareTransport(ctx, d, expectedBoot, (*lifecycleTransport).verify)
}

func (p *Provider) selectHardwareTransport(ctx context.Context, d contracts.Device, expectedBoot string, verify func(*lifecycleTransport, context.Context) error) (*lifecycleTransport, error) {
	kind, err := identityKind(d.PlatformIdentityRef)
	if err != nil || d.Platform != "android" || d.Kind != kind || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n") {
		return nil, errors.New("ANDROID_LIFECYCLE_HARDWARE_BINDING_REQUIRED")
	}
	if expectedBoot != "" && !bootUUID.MatchString(expectedBoot) {
		return nil, errors.New("ANDROID_LIFECYCLE_BOOT_IDENTITY_INVALID")
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devices", "-l"}, Timeout: 5 * time.Second})
	if err != nil {
		failure := &providers.CodedCause{Code: "ANDROID_LIFECYCLE_TRANSPORT_UNCONFIRMED", Cause: err}
		slog.WarnContext(ctx, "Android lifecycle transport inventory failed", "deviceId", d.DeviceID,
			"preparationId", d.PreparationID, "sessionId", d.SessionID,
			"causes", providers.FailureCodes(failure), "diagnosticCauses", providers.FailureCauses(failure))
		return nil, failure
	}
	return p.resolveHardwareTransport(ctx, d, expectedBoot, raw, verify)
}

// A serial/address is a preference, not the hardware identity. Select a live
// alias from this inventory, then prove the exact physical phone/AVD on it.
// This runs on attachment or management, never on a healthy native input.
func (p *Provider) resolveHardwareTransport(ctx context.Context, d contracts.Device, boot string, raw []byte, verify func(*lifecycleTransport, context.Context) error) (*lifecycleTransport, error) {
	rows, err := adbInventory(raw)
	if err != nil {
		return nil, err
	}
	targets := []string{d.DebugTarget}
	seen := map[string]bool{d.DebugTarget: true}
	aliases := []string{}
	selectedState := "absent"
	for _, row := range rows {
		if row.target == d.DebugTarget {
			selectedState = row.state
		}
		if row.state != "device" || seen[row.target] {
			continue
		}
		aliases = append(aliases, row.target)
		seen[row.target] = true
	}
	sort.Strings(aliases)
	targets = append(targets, aliases...)
	var first error
	var selectedFailure error
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id, err := lifecycleTransportID(string(raw), target)
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		transport := &lifecycleTransport{provider: p, id: id, target: target, identity: d.PlatformIdentityRef, boot: boot}
		if err = verify(transport, ctx); err == nil {
			return transport, nil
		}
		if target == d.DebugTarget {
			selectedFailure = err
		}
		if first == nil {
			first = err
		}
	}
	if first == nil {
		first = errors.New("ANDROID_LIFECYCLE_TRANSPORT_UNCONFIRMED")
	}
	// Retain only the selected alias's state and verification failure. The
	// complete inventory and unrelated aliases are not diagnostic output.
	verification := "not_attempted"
	attributes := []any{"deviceId", d.DeviceID, "preparationId", d.PreparationID,
		"sessionId", d.SessionID, "selectedAliasState", selectedState, "causes", providers.FailureCodes(first)}
	if selectedFailure != nil {
		verification = "failed"
		attributes = append(attributes, "selectedDiagnosticCauses", providers.FailureCauses(selectedFailure))
	}
	attributes = append(attributes, "selectedVerification", verification)
	slog.WarnContext(ctx, "Android lifecycle transport selection unconfirmed", attributes...)
	return nil, first
}

func (t *lifecycleTransport) run(ctx context.Context, args []string, timeout time.Duration) ([]byte, error) {
	pinned := append([]string{"-t", t.id}, args...)
	return providers.Run(ctx, providers.Command{Tool: t.provider.Tool, Args: pinned, Timeout: timeout})
}
func (t *lifecycleTransport) shell(ctx context.Context, args []string) ([]byte, error) {
	words := make([]string, len(args))
	for i, arg := range args {
		words[i] = shellWord(arg)
	}
	return t.run(ctx, []string{"shell", strings.Join(words, " ")}, 30*time.Second)
}
func (t *lifecycleTransport) verify(ctx context.Context) error {
	identity, _, err := t.provider.runtimeIdentity(ctx, "-t", t.id)
	if err != nil {
		return &providers.CodedCause{Code: "ANDROID_LIFECYCLE_TRANSPORT_IDENTITY_UNCONFIRMED", Cause: err}
	}
	if identity != t.identity {
		return errors.New("ANDROID_LIFECYCLE_TRANSPORT_IDENTITY_CHANGED")
	}
	if t.boot != "" {
		raw, err := t.shell(ctx, []string{"cat", "/proc/sys/kernel/random/boot_id"})
		if err != nil {
			return &providers.CodedCause{Code: "ANDROID_LIFECYCLE_BOOT_CHANGED_OR_UNCONFIRMED", Cause: err}
		}
		if strings.ToLower(strings.TrimSpace(string(raw))) != t.boot {
			return &providers.CodedCause{Code: "ANDROID_LIFECYCLE_BOOT_CHANGED_OR_UNCONFIRMED", Cause: errors.New("ANDROID_LIFECYCLE_BOOT_OBSERVATION_MISMATCH")}
		}
	}
	return nil
}
