package android

import (
	"context"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/executiontrace"
)

// A browser belongs to a live App process. Bind its reads to the selected
// transport once.
type webViewTransport struct {
	*lifecycleTransport
	network, server string
}

func (p *Provider) pinWebViewTransport(ctx context.Context, d contracts.Device) (*webViewTransport, error) {
	defer executiontrace.Stage(ctx, "webview.transport.bind")()
	network, server, err := adbServerAddress()
	if err != nil {
		return nil, err
	}
	reader := &webViewTransport{network: network, server: server}
	transport, err := p.pinTransport(ctx, d)
	if err != nil {
		return nil, err
	}
	reader.lifecycleTransport = transport
	return reader, nil
}

func (t *webViewTransport) read(ctx context.Context, script string) ([]byte, error) {
	id, err := t.currentID(ctx)
	if err != nil {
		return nil, err
	}
	return readADBShell(ctx, t.network, t.server, id, script)
}
