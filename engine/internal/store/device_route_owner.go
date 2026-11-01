package store

import (
	"context"
	"errors"
	"strings"
)

var ErrDeviceRoutePortBusy = errors.New("DEVICE_ROUTE_PORT_BUSY")

type deviceRoutePortError struct{ cause error }

func (e *deviceRoutePortError) Error() string {
	return ErrDeviceRoutePortBusy.Error() + ": " + e.cause.Error()
}
func (e *deviceRoutePortError) Unwrap() error        { return e.cause }
func (e *deviceRoutePortError) Is(target error) bool { return target == ErrDeviceRoutePortBusy }

// Both route owners write their plan in the same SQLite transaction as their
// closure. The index makes reverse-port admission atomic across owner kinds,
// workspaces and aliases of the same hardware identity.
func (s *Store) EnsureDeviceRoutePortIndex(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS docs_device_route_reverse_owner
 ON docs(json_extract(body,'$.platformIdentityRef'),
 CASE kind WHEN 'proxy_route' THEN json_extract(body,'$.proxyAddress')
 WHEN 'host_service_route' THEN json_extract(body,'$.deviceAddress') END)
 WHERE kind IN ('proxy_route','host_service_route')
 AND json_extract(body,'$.kind')='reverse' AND json_extract(body,'$.state')!='closed'`)
	if err != nil {
		return errors.Join(errors.New("DEVICE_ROUTE_PORT_OWNER_CONFLICT"), err)
	}
	_, err = s.DB.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS docs_device_stream_host_owner
 ON docs(json_extract(body,'$.hostAddress'))
 WHERE kind='device_stream' AND json_extract(body,'$.state')!='closed'`)
	if err != nil {
		return errors.Join(errors.New("DEVICE_STREAM_PORT_OWNER_CONFLICT"), err)
	}
	return nil
}

// Map only this named constraint. Other persistence failures keep their cause.
func DeviceRoutePortError(err error) error {
	if err != nil && !errors.Is(err, ErrDeviceRoutePortBusy) && (strings.Contains(err.Error(), "docs_device_route_reverse_owner") || strings.Contains(err.Error(), "docs_device_stream_host_owner")) {
		return &deviceRoutePortError{cause: err}
	}
	return err
}
