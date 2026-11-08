package harmony

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

const bootCountPrefix = "harmony-boot-count:"

func validBootIdentity(value string) bool {
	if !strings.HasPrefix(value, bootCountPrefix) {
		return false
	}
	text := strings.TrimPrefix(value, bootCountPrefix)
	count, err := strconv.ParseInt(text, 10, 32)
	return err == nil && count >= 0 && strconv.FormatInt(count, 10) == text
}

func bootIdentityFromHello(hello contracts.NativeHello) (providers.RuntimeBootIdentity, error) {
	if hello.Platform != "harmony" || !validBootIdentity(hello.BootIdentity) {
		return providers.RuntimeBootIdentity{}, errors.New("HARMONY_BOOT_IDENTITY_UNCONFIRMED")
	}
	return providers.RuntimeBootIdentity{Value: hello.BootIdentity, Source: "Harmony native hello: public API 21 deviceInfo.bootCount maintained by system startup"}, nil
}

// The exact preparation selects the native observation producer. An execution
// session can be replaced on that producer without changing the system boot.
// Admission also requires its original control binding; cleanup needs only a
// fresh observation of the original boot before removing an existing tuple.
func (p *Provider) bootFromNative(ctx context.Context, d contracts.Device, requireControlBinding bool) (string, error) {
	if err := p.verifyDeviceIdentity(ctx, d); err != nil {
		return "", err
	}
	if d.PreparationID == "" {
		return "", errors.New("HARMONY_BOOT_PREPARATION_REQUIRED")
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return "", err
	}
	if requireControlBinding && agent.ConnectionGeneration() != d.ConnectionGeneration {
		return "", errors.New("HARMONY_BOOT_CONTROL_BINDING_CHANGED")
	}
	var hello contracts.NativeHello
	if err := agent.Call(ctx, "hello", map[string]any{"deviceId": d.DeviceID}, &hello); err != nil {
		return "", err
	}
	if err := providers.ValidateHello(hello, d); err != nil {
		return "", err
	}
	proof, err := bootIdentityFromHello(hello)
	return proof.Value, err
}
