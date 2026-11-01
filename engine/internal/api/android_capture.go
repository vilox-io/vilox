package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
)

func (s *Server) androidCaptureOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	if s.Net == nil || s.Net.AndroidCapture == nil {
		return nil, errors.New("ANDROID_NETWORK_CAPTURE_UNAVAILABLE")
	}
	service := s.Net.AndroidCapture
	x, ws := r.Params, r.WorkspaceID
	switch r.Method {
	case "network.androidCapture.prepare":
		return service.Prepare(ctx, p, ws, str(x, "sessionId"), r.RequestID, stringsParam(x, "appIds"), str(x, "dnsAddress"), str(x, "underlyingNetworkHandle"))
	case "network.androidCapture.consent":
		return service.Consent(ctx, p, ws, str(x, "captureId"), r.RequestID)
	case "network.androidCapture.start":
		return service.Start(ctx, p, ws, str(x, "captureId"), r.RequestID)
	case "network.androidCapture.stop":
		timeout, _ := contracts.JSONInteger(x["timeoutMs"])
		return service.Stop(ctx, p, ws, str(x, "captureId"), r.RequestID, timeout)
	case "network.androidCapture.status":
		return service.Status(ctx, p, ws, str(x, "captureId"), str(x, "originalRequestId"))
	case "network.androidCapture.events":
		limit, _ := contracts.JSONInteger(x["limit"])
		return service.Events(ctx, p, ws, str(x, "captureId"), limit)
	}
	return nil, errors.New("UNKNOWN_METHOD")
}
