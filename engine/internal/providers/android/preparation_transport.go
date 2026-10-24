package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"strconv"
	"strings"
	"time"
)

// A preparation keeps the transport selected while planning. Reconstructing its
// carrier never resolves a reusable address or upgrades an older record.
func (p *Provider) preparationTransport(r contracts.PreparationRecord) (*lifecycleTransport, error) {
	id := providers.BindingString(r, "androidTransportId")
	number, err := strconv.ParseUint(id, 10, 64)
	if err != nil || number == 0 || strconv.FormatUint(number, 10) != id {
		return nil, errors.New("ANDROID_PREPARATION_TRANSPORT_BINDING_REQUIRED")
	}
	target := r.BaseDevice.DebugTarget
	if r.Kind == "wireless" {
		target = providers.Parameter(r, "address")
	}
	kind, err := identityKind(r.BaseDevice.PlatformIdentityRef)
	if err != nil || r.BaseDevice.Platform != "android" || r.BaseDevice.Kind != kind || providers.BindingString(r, "platformIdentityRef") != r.BaseDevice.PlatformIdentityRef || target == "" || strings.ContainsAny(target, " \t\r\n") || providers.BindingString(r, "debugTarget") != target {
		return nil, errors.New("ANDROID_PREPARATION_HARDWARE_BINDING_REQUIRED")
	}
	boot := providers.BindingString(r, "androidBootIdentity")
	if !bootUUID.MatchString(boot) {
		return nil, errors.New("ANDROID_PREPARATION_BOOT_BINDING_REQUIRED")
	}
	return &lifecycleTransport{provider: p, id: id, identity: r.BaseDevice.PlatformIdentityRef, boot: boot}, nil
}

func (p *Provider) verifiedPreparationTransport(ctx context.Context, r contracts.PreparationRecord) (*lifecycleTransport, error) {
	transport, err := p.preparationTransport(r)
	if err != nil {
		return nil, err
	}
	if err := transport.verify(ctx); err != nil {
		return nil, err
	}
	user, err := p.currentUser(ctx, transport)
	if err != nil || user != providers.BindingString(r, "androidUserId") {
		return nil, errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
	}
	return transport, nil
}

// Cleanup may use a replacement carrier only after the complete ADB inventory
// proves the original transport is gone. This local carrier cannot continue
// preparation or change its durable execution binding.
func (p *Provider) cleanupPreparationTransport(ctx context.Context, r contracts.PreparationRecord) (*lifecycleTransport, error) {
	transport, originalErr := p.verifiedPreparationTransport(ctx, r)
	if originalErr == nil {
		return transport, nil
	}
	original, err := p.preparationTransport(r)
	if err != nil {
		return nil, err
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devices", "-l"}, Timeout: 5 * time.Second})
	if err != nil {
		return nil, errors.Join(originalErr, err)
	}
	present, err := preparationTransportPresent(raw, original.id)
	if err != nil {
		return nil, errors.Join(originalErr, err)
	}
	if present {
		return nil, originalErr
	}
	target := providers.BindingString(r, "debugTarget")
	id, err := lifecycleTransportID(string(raw), target)
	if err != nil {
		return nil, err
	}
	transport = &lifecycleTransport{provider: p, id: id, identity: original.identity, boot: original.boot}
	verify := func() error {
		if err := transport.verify(ctx); err != nil {
			return err
		}
		user, err := p.currentUser(ctx, transport)
		if err != nil || user != providers.BindingString(r, "androidUserId") {
			return errors.New("ANDROID_PREPARATION_USER_CHANGED_OR_UNCONFIRMED")
		}
		return nil
	}
	if err := verify(); err != nil {
		return nil, err
	}
	if err := p.verifyOwnedInstallation(ctx, r, transport); err != nil {
		return nil, err
	}
	if err := verify(); err != nil {
		return nil, err
	}
	return transport, nil
}

func transportBoot(ctx context.Context, transport *lifecycleTransport) (string, error) {
	out, err := transport.shell(ctx, []string{"cat", "/proc/sys/kernel/random/boot_id"})
	boot := strings.ToLower(strings.TrimSpace(string(out)))
	if err != nil || !bootUUID.MatchString(boot) {
		return "", errors.New("ANDROID_BOOT_IDENTITY_UNCONFIRMED")
	}
	return boot, nil
}

func (p *Provider) closePreparationForward(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	port, target := providers.BindingInt(r, "forwardPort"), providers.BindingString(r, "forwardTarget")
	if port < 1024 || port > 65535 || target != "tcp:37191" {
		return "", errors.New("FORWARD_RECEIPT_REQUIRED")
	}
	transport, err := p.cleanupPreparationTransport(ctx, r)
	if err != nil {
		return "", err
	}
	local := "tcp:" + strconv.Itoa(port)
	inventory := func() (bool, error) {
		raw, err := transport.run(ctx, []string{"forward", "--list"}, 5*time.Second)
		if err != nil {
			return false, err
		}
		return androidForwardPresent(raw, providers.BindingString(r, "debugTarget"), local, target)
	}
	present, err := inventory()
	if err != nil {
		return "", err
	}
	if present {
		if _, err = transport.run(ctx, []string{"forward", "--remove", local}, 5*time.Second); err != nil {
			return "", err
		}
		present, err = inventory()
		if err != nil || present {
			return "", errors.New("FORWARD_CLOSURE_UNCONFIRMED")
		}
	}
	return "owned-forward-absent:" + providers.BindingString(r, "debugTarget") + ":" + local, nil
}

func (p *Provider) closeWirelessConnection(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	if r.Kind != "wireless" {
		return "", errors.New("PREPARATION_CLOSURE_KIND_UNSUPPORTED")
	}
	transport, err := p.preparationTransport(r)
	if err != nil {
		return "", err
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devices", "-l"}, Timeout: 5 * time.Second})
	if err != nil {
		return "", err
	}
	present, err := preparationTransportPresent(raw, transport.id)
	if err != nil {
		return "", err
	}
	if present {
		// ADB's host:disconnect service addresses a serial, ignoring -t. There
		// is no atomic disconnect for this retained transport, so do not send
		// an address-level mutation after an identity check.
		return "", errors.New("ANDROID_WIRELESS_DISCONNECT_TRANSPORT_UNSUPPORTED")
	}
	return "owned-adb-transport-absent:" + transport.id, nil
}

func preparationTransportPresent(raw []byte, transportID string) (bool, error) {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(raw) == 0 || raw[len(raw)-1] != '\n' || lines[0] != "List of devices attached" {
		return false, errors.New("ANDROID_TRANSPORT_INVENTORY_UNCONFIRMED")
	}
	seen, present := map[string]bool{}, false
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) < 2 {
			return false, errors.New("ANDROID_TRANSPORT_INVENTORY_UNCONFIRMED")
		}
		switch fields[1] {
		case "device", "offline", "unauthorized", "authorizing", "connecting", "bootloader", "recovery", "rescue", "sideload", "host":
		default:
			return false, errors.New("ANDROID_TRANSPORT_INVENTORY_UNCONFIRMED")
		}
		ids := []string{}
		for _, field := range fields[2:] {
			if strings.HasPrefix(field, "transport_id:") {
				id := strings.TrimPrefix(field, "transport_id:")
				number, err := strconv.ParseUint(id, 10, 64)
				if err != nil || number == 0 || strconv.FormatUint(number, 10) != id {
					return false, errors.New("ANDROID_TRANSPORT_INVENTORY_UNCONFIRMED")
				}
				ids = append(ids, id)
			}
		}
		if len(ids) != 1 || seen[ids[0]] {
			return false, errors.New("ANDROID_TRANSPORT_INVENTORY_UNCONFIRMED")
		}
		seen[ids[0]] = true
		present = present || ids[0] == transportID
	}
	return present, nil
}
