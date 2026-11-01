package android

import (
	"context"
	"errors"
	"net"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
)

type deviceStreamCarrier struct{ provider *Provider }

func (p *Provider) DeviceStreamCarrier() devicestream.Carrier { return &deviceStreamCarrier{p} }

func (c *deviceStreamCarrier) Plan(ctx context.Context, d contracts.Device, port int, _ string) (devicestream.Plan, error) {
	if port < 1 || port > 65535 {
		return devicestream.Plan{}, devicestream.Reject("DEVICE_STREAM_DECLARATION_INVALID")
	}
	t, err := c.provider.pinTransport(ctx, d, d.BootIdentity)
	if err != nil {
		return devicestream.Plan{}, err
	}
	return devicestream.Plan{Kind: "socket", Metadata: map[string]string{"transportId": t.id, "identity": t.identity, "target": t.target, "boot": t.boot}}, nil
}

func (c *deviceStreamCarrier) transport(ctx context.Context, r devicestream.Record) (*lifecycleTransport, error) {
	m := r.Metadata
	id, err := strconv.ParseUint(m["transportId"], 10, 64)
	if r.Platform != "android" || r.Kind != "socket" || r.DevicePort < 1 || r.DevicePort > 65535 || err != nil || id == 0 || strconv.FormatUint(id, 10) != m["transportId"] ||
		m["identity"] != r.PlatformIdentityRef || m["target"] == "" || m["boot"] != r.BootIdentity || m["boot"] != "" && !bootUUID.MatchString(m["boot"]) {
		return nil, devicestream.Reject("ANDROID_DEVICE_STREAM_BINDING_INVALID")
	}
	t := &lifecycleTransport{provider: c.provider, id: m["transportId"], target: m["target"], identity: r.PlatformIdentityRef, boot: m["boot"]}
	return t, t.verify(ctx)
}

func (c *deviceStreamCarrier) Open(ctx context.Context, r devicestream.Record) (net.Conn, string, error) {
	t, err := c.transport(ctx, r)
	if err != nil {
		return nil, "", &devicestream.Error{Code: "ANDROID_DEVICE_STREAM_PRECHECK_FAILED", BeforeEffect: true, Cause: err}
	}
	network, server, err := adbServerAddress()
	if err != nil {
		return nil, "", &devicestream.Error{Code: "ANDROID_DEVICE_STREAM_PRECHECK_FAILED", BeforeEffect: true, Cause: err}
	}
	conn, err := openADBStream(ctx, network, server, t.id, "tcp:"+strconv.Itoa(r.DevicePort))
	if err == nil {
		err = t.verify(ctx)
	}
	if err != nil {
		if conn != nil {
			if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
				return nil, "", errors.Join(err, closeErr)
			}
		}
		return nil, "", &devicestream.Error{Code: "ANDROID_DEVICE_STREAM_OPEN_FAILED_CLOSED", ClosedProof: devicestream.Proof("owned-adb-stream-closed", r), Cause: err}
	}
	return conn, devicestream.Proof("pinned-adb-stream", r), nil
}

func (c *deviceStreamCarrier) Verify(ctx context.Context, r devicestream.Record) error {
	_, err := c.transport(ctx, r)
	return err
}
func (*deviceStreamCarrier) Close(context.Context, devicestream.Record) (string, error) {
	return "", devicestream.Reject("DEVICE_STREAM_LOCAL_SOCKET_OWNER_REQUIRED")
}
func (*deviceStreamCarrier) ConfirmAbsent(context.Context, devicestream.Record) (string, error) {
	return "", errors.New("DEVICE_STREAM_ORIGINAL_SOCKET_OWNER_UNCONFIRMED")
}
