package android

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
)

// A browser belongs to a live App process, not to the lifetime of a phone. Bind
// its OS reads to the verified transport's current boot once. Each later process
// snapshot checks that same runtime on its own selected ADB stream. Reboot or
// transport reassignment invalidates this browser and requires fresh discovery;
// it does not fence the phone or change native-input recovery.
type webViewTransport struct {
	*lifecycleTransport
	network, server, runtimeBoot string
}

func (p *Provider) pinWebViewTransport(ctx context.Context, d contracts.Device) (*webViewTransport, error) {
	defer executiontrace.Stage(ctx, "webview.transport.bind")()
	network, server, err := adbServerAddress()
	if err != nil {
		return nil, err
	}
	reader := &webViewTransport{network: network, server: server}
	_, err = p.selectHardwareTransport(ctx, d, "", func(t *lifecycleTransport, ctx context.Context) error {
		reader.lifecycleTransport = t
		return reader.bindRuntime(ctx)
	})
	if err != nil {
		return nil, err
	}
	return reader, nil
}

func (reader *webViewTransport) bindRuntime(ctx context.Context) error {
	readBoot := func() (string, error) {
		raw, err := reader.read(ctx, "cat /proc/sys/kernel/random/boot_id")
		if err != nil {
			return "", fmt.Errorf("ANDROID_WEBVIEW_RUNTIME_UNCONFIRMED: %w", err)
		}
		boot := strings.TrimSpace(string(raw))
		if !bootUUID.MatchString(boot) {
			return "", errors.New("ANDROID_WEBVIEW_RUNTIME_UNCONFIRMED")
		}
		return boot, nil
	}
	before, err := readBoot()
	if err != nil {
		return err
	}
	// Bind the boot fact around a full hardware/official AVD identity proof.
	// Numeric ADB handles can be reassigned when the server restarts.
	if err := reader.lifecycleTransport.verify(ctx); err != nil {
		return err
	}
	after, err := readBoot()
	if err != nil {
		return err
	}
	if before != after {
		return errors.New("ANDROID_WEBVIEW_RUNTIME_CHANGED")
	}
	reader.runtimeBoot = before
	return nil
}

func (t *webViewTransport) read(ctx context.Context, script string) ([]byte, error) {
	return readADBShell(ctx, t.network, t.server, t.id, script)
}
