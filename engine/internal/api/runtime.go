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
			return authz.Operator(), nil
		}
		switch r.Header.Get("X-Vilox-Client") {
		case "mcp":
			return authz.Client("mcp"), nil
		case "worker":
			attempt := r.Header.Get("X-Vilox-Attempt")
			if attempt == "" {
				return authz.Principal{}, errors.New("ATTEMPT_REQUIRED")
			}
			return authz.Worker(attempt), nil
		default:
			return authz.Client("program"), nil
		}
	}
	return authz.Principal{}, errors.New("LOCAL_PEER_REJECTED")
}
func runtimeMethod(method string) bool {
	switch method {
	case "engine.status", "engine.stop":
		return true
	}
	return false
}
func closureMethod(method string) bool {
	switch method {
	case "run.cancel", "run.cancelDevice", "network.close", "network.decodeStream.close", "manual.close", "manual.stop", "device.closePreparationResources", "device.route.close", "device.app.sdk.close", "recording.stop":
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
