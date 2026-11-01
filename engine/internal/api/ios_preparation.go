package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/proxyroute/iospreparation"
)

// A public request selects existing Engine owners. Device, listener, CA and
// route identities are constructed by the netplane, never accepted from RPC.
func (s *Server) iosPreparationOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	if s.Net == nil || s.Net.IOSPreparation == nil {
		return nil, errors.New("IOS_PREPARATION_COMPONENT_UNAVAILABLE")
	}
	service := s.Net.IOSPreparation
	x, workspace := r.Params, r.WorkspaceID
	switch r.Method {
	case "network.iosPreparation.snapshot":
		return service.Snapshot(ctx)
	case "network.iosPreparation.plan":
		return service.Plan(ctx, workspace, str(x, "sessionId"), netplane.IOSPreparationPlanOptions{
			AppID: str(x, "appId"), ServiceIDs: stringsParam(x, "serviceIds"), DeliveryURL: str(x, "deliveryUrl"),
		})
	case "network.iosPreparation.get":
		return service.Get(ctx, workspace, str(x, "planId"))
	case "network.iosPreparation.apply":
		return service.Apply(ctx, workspace, str(x, "planId"), iospreparation.Authorization{
			PlanHash: str(x, "planHash"), BindingHash: str(x, "bindingHash"),
			SharedHostApproved: boolean(x, "sharedHostApproved"), ServiceIDs: stringsParam(x, "serviceIds"),
		})
	case "network.iosPreparation.verify":
		return service.Verify(ctx, workspace, str(x, "planId"))
	case "network.iosPreparation.close":
		if p.Require("network.manual", workspace, true) == nil {
			return service.CloseInteractive(ctx, workspace, str(x, "planId"))
		}
		return service.Close(ctx, workspace, str(x, "planId"))
	case "network.iosPreparation.materials":
		return service.Materials(ctx, workspace, str(x, "planId"))
	}
	return nil, errors.New("UNKNOWN_METHOD")
}
