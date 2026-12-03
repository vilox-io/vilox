package android

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
)

// A browser belongs to a live App process. Bind its reads to the verified
// transport once; each later call reads the process start time on that stream.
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
	transport, err := p.pinTransport(ctx, d, "")
	if err != nil {
		return nil, err
	}
	reader.lifecycleTransport = transport
	if err = reader.bindRuntime(ctx); err != nil {
		return nil, err
	}
	return reader, nil
}

func (reader *webViewTransport) bindRuntime(ctx context.Context) error {
	raw, err := reader.read(ctx, "cat /proc/sys/kernel/random/boot_id")
	if err != nil {
		return err
	}
	boot := strings.TrimSpace(string(raw))
	if !bootUUID.MatchString(boot) {
		return errors.New("invalid Android boot identity")
	}
	reader.runtimeBoot = boot
	return nil
}

func (t *webViewTransport) read(ctx context.Context, script string) ([]byte, error) {
	return readADBShell(ctx, t.network, t.server, t.id, script)
}
