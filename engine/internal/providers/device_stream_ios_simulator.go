package providers

import (
	"context"
	"net"

	"dev.vilox/engine/internal/devicestream"
)

func (c *IOSDeviceStreamCarrier) openSimulatorAppSocket(ctx context.Context, r devicestream.Record) (net.Conn, error) {
	addr := r.Metadata["sdkAddress"]
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
	if err != nil {
		return nil, err
	}
	return conn, nil
}
