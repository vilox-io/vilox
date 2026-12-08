package harmony

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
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
		return providers.RuntimeBootIdentity{}, errors.New("HARMONY_BOOT_IDENTITY_INVALID")
	}
	return providers.RuntimeBootIdentity{Value: hello.BootIdentity, Source: "Harmony native hello: public API 21 deviceInfo.bootCount maintained by system startup"}, nil
}

func (p *Provider) bootFromNative(ctx context.Context, d contracts.Device) (string, error) {
	if d.PreparationID == "" {
		return "", errors.New("HARMONY_BOOT_PREPARATION_REQUIRED")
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
	proof, err := bootIdentityFromHello(hello)
	return proof.Value, err
}
