package ios

import (
	"context"
	"net"
	"strconv"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func (p *Provider) OpenDeviceEndpoint(ctx context.Context, d contracts.Device, port int) (string, func(context.Context) error, error) {
	udid, simulator, err := iosTarget(d)
	if err != nil {
		return "", nil, err
	}
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if simulator {
		if err := providers.VerifyIOSSimulator(ctx, p.Tool, d); err != nil {
			return "", nil, err
		}
		dial := func(dialCtx context.Context) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(dialCtx, "tcp", address)
		}
		return providers.ListenDeviceEndpoint(ctx, dial)
	}
	record := contracts.PreparationRecord{BaseDevice: d}
	physical := providers.IOSPhysicalDialer(udid, port,
		func(dialCtx context.Context) bool { return p.usbAttached(dialCtx, record) },
		func(dialCtx context.Context) (string, error) { return p.tunnelAddress(dialCtx, record) })
	dial := func(dialCtx context.Context) (net.Conn, error) {
		return physical(dialCtx, "tcp", address)
	}
	return providers.ListenDeviceEndpoint(ctx, dial)
}
