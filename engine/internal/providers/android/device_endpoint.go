package android

import (
	"context"
	"net"
	"strconv"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func (p *Provider) OpenDeviceEndpoint(ctx context.Context, d contracts.Device, port int) (string, func(context.Context) error, error) {
	network, server, err := adbServerAddress()
	if err != nil {
		return "", nil, err
	}
	transport, err := p.pinTransport(ctx, d)
	if err != nil {
		return "", nil, err
	}
	service := "tcp:" + strconv.Itoa(port)
	dial := func(dialCtx context.Context) (net.Conn, error) {
		transportID, err := transport.currentID(dialCtx)
		if err != nil {
			return nil, err
		}
		return openADBStream(dialCtx, network, server, transportID, service)
	}
	return providers.ListenDeviceEndpoint(ctx, dial)
}
