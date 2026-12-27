package api

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/publish"
)

func (s *Server) envVarsService() *envvars.Service {
	return &envvars.Service{Store: s.Store}
}

func (s *Server) envVarsOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	service := s.envVarsService()
	switch r.Method {
	case "env.vars.get":
		return service.Status(ctx, r.WorkspaceID)
	case "env.vars.resolve":
		identity, ok := ctx.Value(transportKey{}).(transportIdentity)
		if !ok || !identity.Operator {
			return nil, errors.New("ENV_VAR_RESOLVE_OPERATOR_REQUIRED")
		}
		values, err := service.Resolve(ctx, r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		return contracts.EnvVarResolved{Values: values}, nil
	case "env.vars.set":
		values := map[string]contracts.EnvVarEntry{}
		if raw := r.Params["values"]; raw != nil {
			decoded, err := decodeParams[map[string]contracts.EnvVarEntry](raw)
			if err != nil {
				return nil, err
			}
			values = decoded
			for key, entry := range values {
				if entry.PublishOrigin != "" && (key != publish.TokenKey || !publish.ValidOrigin(entry.PublishOrigin)) {
					return nil, errors.New("PUBLISH_CREDENTIAL_ORIGIN_INVALID")
				}
			}
		}
		remove := []string{}
		if raw := r.Params["remove"]; raw != nil {
			decoded, err := decodeParams[[]string](raw)
			if err != nil {
				return nil, err
			}
			remove = decoded
		}
		if len(values) == 0 && len(remove) == 0 {
			return nil, errors.New("ENV_VAR_UPDATE_REQUIRED")
		}
		s.mutation.Lock()
		defer s.mutation.Unlock()
		return service.Set(ctx, r.WorkspaceID, values, remove)
	}
	return nil, errors.New("UNKNOWN_METHOD")
}
