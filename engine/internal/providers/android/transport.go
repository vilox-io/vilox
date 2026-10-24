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

// A network address can be reassigned to another phone between adb calls.
// Lifecycle commands select one observed ADB transport and never fall back to
// the address. Native journal commands retain their execution ownership binding.
type lifecycleTransport struct {
	provider *Provider
	id       string
	identity string
	boot     string
}

func (p *Provider) pinLifecycleTransport(ctx context.Context, d contracts.Device) (*lifecycleTransport, error) {
	return p.pinTransport(ctx, d, d.BootIdentity)
}

// expectedBoot belongs to an existing lifecycle owner. A fresh preparation
// selects the exact hardware/ADB transport first, then records its current boot
// before any effect; it must not inherit the previous preparation's boot.
func (p *Provider) pinTransport(ctx context.Context, d contracts.Device, expectedBoot string) (*lifecycleTransport, error) {
	kind, err := identityKind(d.PlatformIdentityRef)
	if err != nil || d.Platform != "android" || d.Kind != kind || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n") {
		return nil, errors.New("ANDROID_LIFECYCLE_HARDWARE_BINDING_REQUIRED")
	}
	if expectedBoot != "" && !bootUUID.MatchString(expectedBoot) {
		return nil, errors.New("ANDROID_LIFECYCLE_BOOT_IDENTITY_INVALID")
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devices", "-l"}, Timeout: 5 * time.Second})
	if err != nil {
		return nil, errors.New("ANDROID_LIFECYCLE_TRANSPORT_UNCONFIRMED")
	}
	id, err := lifecycleTransportID(string(raw), d.DebugTarget)
	if err != nil {
		return nil, err
	}
	transport := &lifecycleTransport{provider: p, id: id, identity: d.PlatformIdentityRef, boot: expectedBoot}
	if err = transport.verify(ctx); err != nil {
		return nil, err
	}
	return transport, nil
}

func lifecycleTransportID(inventory, target string) (string, error) {
	matches, selected := 0, ""
	identities := map[string]int{}
	for _, line := range strings.Split(inventory, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || strings.HasPrefix(line, "List of devices") {
			continue
		}
		ids := []string{}
		for _, field := range fields[2:] {
			if strings.HasPrefix(field, "transport_id:") {
				raw := strings.TrimPrefix(field, "transport_id:")
				number, err := strconv.ParseUint(raw, 10, 64)
				if err != nil || number == 0 {
					ids = append(ids, "")
				} else {
					ids = append(ids, strconv.FormatUint(number, 10))
				}
			}
		}
		for _, id := range ids {
			identities[id]++
		}
		if fields[0] != target {
			continue
		}
		matches++
		if fields[1] != "device" || len(ids) != 1 || ids[0] == "" {
			return "", errors.New("ANDROID_LIFECYCLE_TRANSPORT_UNCONFIRMED")
		}
		selected = ids[0]
	}
	if matches != 1 || selected == "" || identities[selected] != 1 {
		return "", errors.New("ANDROID_LIFECYCLE_TRANSPORT_UNCONFIRMED")
	}
	return selected, nil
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
	if err != nil || identity != t.identity {
		return errors.New("ANDROID_LIFECYCLE_TRANSPORT_IDENTITY_CHANGED")
	}
	if t.boot != "" {
		raw, err := t.shell(ctx, []string{"cat", "/proc/sys/kernel/random/boot_id"})
		if err != nil || strings.ToLower(strings.TrimSpace(string(raw))) != t.boot {
			return errors.New("ANDROID_LIFECYCLE_BOOT_CHANGED_OR_UNCONFIRMED")
		}
	}
	return nil
}
