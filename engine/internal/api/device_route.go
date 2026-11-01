package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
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
