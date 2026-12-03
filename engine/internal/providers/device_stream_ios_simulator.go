package providers

import (
	"context"
	"net"
	"strconv"

	"dev.vilox/engine/internal/devicestream"
)

func (c *IOSDeviceStreamCarrier) openSimulatorAppSocket(ctx context.Context, r devicestream.Record) (net.Conn, string, error) {
	addr := r.Metadata["sdkAddress"]
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
	if err != nil {
		return nil, "", err
	}
	return conn, devicestream.Proof("simulator-sdk-app-socket:"+strconv.Itoa(r.DevicePort), r), nil
}
