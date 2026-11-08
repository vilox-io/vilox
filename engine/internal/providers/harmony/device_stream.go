package harmony

import (
	"context"
	"errors"
	"net"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
)

type deviceStreamCarrier struct{ provider *Provider }

func (p *Provider) DeviceStreamCarrier() devicestream.Carrier { return &deviceStreamCarrier{p} }

func streamNodes(r devicestream.Record) (string, string, error) {
	host, port, err := net.SplitHostPort(r.HostAddress)
	n, parseErr := strconv.Atoi(port)
	if err != nil || parseErr != nil || host != "127.0.0.1" || n < 1 || n > 65535 || strconv.Itoa(n) != port || r.DevicePort < 1 || r.DevicePort > 65535 || r.Kind != "forward" {
		return "", "", devicestream.Reject("HARMONY_DEVICE_STREAM_BINDING_INVALID")
	}
	return "tcp:" + port, "tcp:" + strconv.Itoa(r.DevicePort), nil
}

// HDC's host forward namespace is shared by every selected device. Removal is
// tuple-based, so a reverse with the same tuple also prevents ownership proof.
func streamForwardPresent(rows []proxyroute.Mapping, target, local, remote string) (bool, error) {
	found := false
	for _, row := range rows {
		if row.Target == target && row.First == local && row.Second == remote && row.Direction != "forward" {
			return false, errors.New("HARMONY_DEVICE_STREAM_DIRECTION_AMBIGUOUS")
		}
		if row.Direction != "forward" || row.First != local {
			continue
		}
		if found || row.Target != target || row.Second != remote {
			return false, errors.New("HARMONY_DEVICE_STREAM_FORWARD_OWNER_CHANGED")
		}
		found = true
	}
	return found, nil
}

// A different owner may reuse the local port after our tuple disappeared.
// That does not recreate our resource or grant permission to remove theirs.
// Retain the existing direction ambiguity fence for an identical tuple.
func streamOriginalTuplePresent(rows []proxyroute.Mapping, target, local, remote string) bool {
	for _, row := range rows {
		if row.Target == target && row.First == local && row.Second == remote {
			return true
		}
	}
	return false
}

func (c *deviceStreamCarrier) Plan(ctx context.Context, d contracts.Device, port int, address string) (devicestream.Plan, error) {
	if err := c.identity(ctx, d); err != nil {
		return devicestream.Plan{}, err
	}
	r := devicestream.Record{HostAddress: address, DevicePort: port, Kind: "forward"}
	local, remote, err := streamNodes(r)
	if err != nil {
		return devicestream.Plan{}, err
	}
	rows, err := c.provider.proxyInventory(ctx, d.DebugTarget)
	if err != nil {
		return devicestream.Plan{}, err
	}
	found, err := streamForwardPresent(rows, d.DebugTarget, local, remote)
	if err != nil || found {
		return devicestream.Plan{}, errors.Join(err, devicestream.Reject("DEVICE_ROUTE_PORT_BUSY"))
	}
	metadata := map[string]string{"boot": d.BootIdentity, "target": d.DebugTarget, "local": local, "remote": remote}
	if d.BootIdentity != "" {
		metadata["preparationId"] = d.PreparationID
	}
	return devicestream.Plan{Kind: "forward", Metadata: metadata}, nil
}

func (c *deviceStreamCarrier) identity(ctx context.Context, d contracts.Device) error {
	if d.BootIdentity == "" {
		return c.provider.verifyDeviceIdentity(ctx, d)
	}
	if !validBootIdentity(d.BootIdentity) {
		return devicestream.Reject("HARMONY_DEVICE_STREAM_BOOT_IDENTITY_INVALID")
	}
	boot, err := c.provider.bootFromNative(ctx, d, true)
	if err != nil || boot != d.BootIdentity {
		return errors.Join(err, devicestream.Reject("HARMONY_DEVICE_STREAM_BOOT_CHANGED"))
	}
	return nil
}

func streamBinding(r devicestream.Record) (string, string, contracts.Device, error) {
	local, remote, err := streamNodes(r)
	if err != nil || r.Metadata["target"] != r.DebugTarget || r.Metadata["local"] != local || r.Metadata["remote"] != remote ||
		r.Metadata["boot"] != r.BootIdentity || r.BootIdentity != "" && (!validBootIdentity(r.BootIdentity) || r.Metadata["preparationId"] == "") || r.BootIdentity == "" && r.Metadata["preparationId"] != "" {
		return "", "", contracts.Device{}, devicestream.Reject("HARMONY_DEVICE_STREAM_BINDING_INVALID")
	}
	d := devicestream.Device(r)
	d.PreparationID = r.Metadata["preparationId"]
	return local, remote, d, nil
}

func (c *deviceStreamCarrier) verify(ctx context.Context, r devicestream.Record) (string, string, error) {
	local, remote, d, err := streamBinding(r)
	if err != nil {
		return "", "", err
	}
	if err := c.identity(ctx, d); err != nil {
		return "", "", err
	}
	return local, remote, nil
}

func (c *deviceStreamCarrier) Open(ctx context.Context, r devicestream.Record) (net.Conn, string, error) {
	local, remote, err := c.verify(ctx, r)
	if err != nil {
		return nil, "", &devicestream.Error{Code: "HARMONY_DEVICE_STREAM_PRECHECK_FAILED", BeforeEffect: true, Cause: err}
	}
	rows, err := c.provider.proxyInventory(ctx, r.DebugTarget)
	if err != nil {
		return nil, "", &devicestream.Error{Code: "HARMONY_DEVICE_STREAM_INVENTORY_UNAVAILABLE", BeforeEffect: true, Cause: err}
	}
	found, err := streamForwardPresent(rows, r.DebugTarget, local, remote)
	if err != nil || found {
		return nil, "", devicestream.Reject("DEVICE_ROUTE_PORT_BUSY")
	}
	_, err = providers.Run(ctx, providers.Command{Tool: c.provider.Tool, Args: []string{"-t", r.DebugTarget, "fport", local, remote}, Timeout: 5 * time.Second})
	if err != nil {
		return nil, "", err
	}
	if err := c.Verify(ctx, r); err != nil {
		return nil, "", err
	}
	return nil, devicestream.Proof("owned-hdc-app-forward", r), nil
}

func (c *deviceStreamCarrier) Verify(ctx context.Context, r devicestream.Record) error {
	local, remote, err := c.verify(ctx, r)
	if err != nil {
		return err
	}
	rows, err := c.provider.proxyInventory(ctx, r.DebugTarget)
	if err != nil {
		return err
	}
	found, err := streamForwardPresent(rows, r.DebugTarget, local, remote)
	if err != nil || !found {
		return errors.Join(err, errors.New("HARMONY_DEVICE_STREAM_FORWARD_UNCONFIRMED"))
	}
	_, _, err = c.verify(ctx, r)
	return err
}

func (c *deviceStreamCarrier) Close(ctx context.Context, r devicestream.Record) (proof string, resultErr error) {
	dispatched := false
	defer func() {
		if resultErr != nil && !dispatched {
			resultErr = &devicestream.Error{Code: "HARMONY_DEVICE_STREAM_CLOSE_NOT_DISPATCHED", BeforeEffect: true, Cause: resultErr}
		}
	}()
	local, remote, device, err := streamBinding(r)
	if err != nil {
		return "", err
	}
	rows, err := c.provider.proxyInventory(ctx, r.DebugTarget)
	if err != nil {
		return "", err
	}
	if !streamOriginalTuplePresent(rows, r.DebugTarget, local, remote) {
		return devicestream.Proof("owned-hdc-app-forward-absent", r), nil
	}
	found, err := streamForwardPresent(rows, r.DebugTarget, local, remote)
	if err != nil {
		return "", err
	}
	if found {
		// Absent tuples settle without any native executor. An existing tuple
		// may be removed only while this exact hardware/boot is observed.
		if device.BootIdentity == "" {
			err = c.provider.verifyDeviceIdentity(ctx, device)
		} else {
			var boot string
			boot, err = c.provider.Boot(ctx, device)
			if err == nil && boot != device.BootIdentity {
				err = devicestream.Reject("HARMONY_DEVICE_STREAM_BOOT_CHANGED")
			}
		}
		if err != nil {
			return "", err
		}
		dispatched = true
		_, removeErr := providers.Run(ctx, providers.Command{Tool: c.provider.Tool, Args: []string{"-t", r.DebugTarget, "fport", "rm", local, remote}, Timeout: 5 * time.Second})
		if removeErr != nil {
			// HDC forward has no independent FIN/half-close receipt. A failed
			// remove command is therefore an unconfirmed transport termination,
			// even if a later inventory happens to be empty.
			return "", removeErr
		}
	}
	return c.ConfirmAbsent(ctx, r)
}

func (c *deviceStreamCarrier) ConfirmAbsent(ctx context.Context, r devicestream.Record) (string, error) {
	local, remote, _, err := streamBinding(r)
	if err != nil {
		return "", err
	}
	rows, err := c.provider.proxyInventory(ctx, r.DebugTarget)
	if err != nil {
		return "", err
	}
	found, err := streamForwardPresent(rows, r.DebugTarget, local, remote)
	if err != nil {
		return "", err
	}
	if found || streamOriginalTuplePresent(rows, r.DebugTarget, local, remote) {
		return "", errors.New("HARMONY_DEVICE_STREAM_FORWARD_STILL_PRESENT")
	}
	return devicestream.Proof("owned-hdc-app-forward-absent", r), nil
}
