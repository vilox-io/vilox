package api

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/runtimecontrol"
	"errors"
	"net/http"
)

type transportKey struct{}
type transportIdentity struct{ Verified, Operator bool }

func (s *Server) authenticate(r *http.Request) (authz.Principal, error) {
	if identity, ok := r.Context().Value(transportKey{}).(transportIdentity); ok {
		if !identity.Verified {
			return authz.Principal{}, errors.New("LOCAL_PEER_REJECTED")
		}
		if identity.Operator {
			if r.Header.Get("Authorization") != "" {
				return authz.Principal{}, errors.New("OPERATOR_BEARER_REJECTED")
			}
			return s.Auth.Operator(r.Context())
		}
	}
	return s.Auth.Authenticate(r.Context(), r.Header.Get("Authorization"))
}
func runtimeMethod(method string) bool {
	switch method {
	case "engine.status", "engine.stop", "engine.shutdownStatus":
		return true
	}
	return false
}
func closureMethod(method string) bool {
	switch method {
	case "auth.closeMcp", "run.cancel", "run.cancelDevice", "network.close", "network.decodeStream.close", "network.iosPreparation.close", "network.androidCapture.stop", "network.androidCapture.events", "manual.close", "manual.stop", "device.closePreparationResources", "device.app.releaseUnknown", "device.route.close", "device.app.sdk.close", "recording.stop":
		return true
	}
	return false
}
func (s *Server) runtimeOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	if s.Runtime == nil {
		return nil, errors.New("RUNTIME_UNAVAILABLE")
	}
	switch r.Method {
	case "engine.status":
		return s.Runtime.Status(ctx)
	case "engine.stop":
		status, err := s.Runtime.Stop(ctx, str(r.Params, "expectedRuntimeId"), boolean(r.Params, "drain"))
		if err != nil {
			return status, err
		}
		if boolean(r.Params, "drain") {
			s.cancelArchiveStreams()
		}
		return ownedResponse{value: status, release: s.Runtime.StartStop}, nil
	case "engine.shutdownStatus":
		status, err := s.Runtime.Status(ctx)
		if err == nil && status.ShutdownID != str(r.Params, "shutdownId") {
			err = errors.New("SHUTDOWN_ID_MISMATCH")
		}
		return status, err
	}
	return nil, errors.New("UNKNOWN_METHOD")
}
func (s *Server) RuntimeResources(ctx context.Context) ([]runtimecontrol.Resource, error) {
	resources, err := s.Store.LiveRuntimeResources(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]runtimecontrol.Resource, 0, len(resources))
	for _, r := range resources {
		out = append(out, runtimecontrol.Resource{Kind: r.Kind, ID: r.ID, WorkspaceID: r.Workspace})
	}
	return out, nil
}
