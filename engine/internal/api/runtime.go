package api

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authz"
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
	case "engine.status", "engine.stop", "engine.update", "engine.updateStatus", "service.install", "service.uninstall", "service.status":
		return true
	}
	return false
}

// allowedWhileClosing admits the one mutating request that must still reach a
// run while the Engine drains.
func allowedWhileClosing(method string) bool {
	return method == "run.cancel"
}
func (s *Server) runtimeOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	if s.Runtime == nil {
		return nil, errors.New("RUNTIME_UNAVAILABLE")
	}
	switch r.Method {
	case "engine.status":
		return s.Runtime.Status(), nil
	case "engine.stop":
		drain, _ := r.Params["drain"].(bool)
		status, err := s.Runtime.Stop(drain)
		if err != nil {
			return status, err
		}
		return ownedResponse{value: status, release: s.Runtime.StartStop}, nil
	case "engine.updateStatus":
		if s.Updater == nil {
			return contracts.UpdateStatus{State: "idle"}, nil
		}
		return s.Updater.Status(), nil
	case "engine.update":
		if s.Updater == nil {
			return contracts.UpdateStatus{State: "idle"}, nil
		}
		return s.Updater.Nudge(), nil
	case "service.install", "service.uninstall", "service.status":
		// The service commands run in the local CLI process, never inside the
		// Engine they start or stop: uninstall would be suicide by RPC. The
		// contract carries the methods so the CLI surface documents them; the
		// Engine's honest answer is that they are managed locally.
		return nil, errors.New("SERVICE_MANAGED_LOCALLY")
	}
	return nil, errors.New("UNKNOWN_METHOD")
}
