package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/netplane"
)

func (s *Server) deviceRouteOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	if s.HostRoutes == nil {
		return nil, errors.New("DEVICE_ROUTE_MANAGER_UNAVAILABLE")
	}
	switch r.Method {
	case "device.route.create":
		request, err := decodeParams[devicehostroute.Request](r.Params)
		if err != nil {
			return nil, err
		}
		if request.UpstreamTLS != nil {
			ca, err := netplane.ReadHostCA(s.Store)
			if err != nil {
				return nil, err
			}
			der, err := base64.StdEncoding.Strict().DecodeString(request.UpstreamTLS.CaDer)
			if err != nil || !bytes.Equal(der, ca.Cert.Raw) {
				return nil, errors.New("DEVICE_ROUTE_VILOX_CA_REQUIRED")
			}
		}
		return s.HostRoutes.Create(ctx, r.WorkspaceID, request)
	case "device.route.get":
		return s.HostRoutes.Get(ctx, r.WorkspaceID, str(r.Params, "routeId"))
	case "device.route.close":
		return s.HostRoutes.Close(ctx, r.WorkspaceID, str(r.Params, "routeId"))
	case "device.route.list":
		return s.HostRoutes.List(ctx, r.WorkspaceID)
	}
	return nil, errors.New("UNKNOWN_METHOD")
}
