package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (s *Server) coverageOperation(ctx context.Context, request contracts.APIRequest) (any, error) {
	params, workspace := request.Params, request.WorkspaceID
	switch request.Method {
	case "coverage.preview":
		return s.Orchestrator.PreviewCoverage(ctx, workspace, str(params, "path"))
	case "coverage.import":
		revision, err := decodeParams[int64](params["expectedRevision"])
		if err != nil {
			return nil, err
		}
		return s.Orchestrator.ImportCoverage(ctx, workspace, str(params, "path"), str(params, "sourceHash"), revision)
	case "coverage.list":
		return s.Orchestrator.CoverageAssets(ctx, workspace)
	case "coverage.get":
		var revision int64
		if value, exists := params["revision"]; exists {
			var err error
			revision, err = decodeParams[int64](value)
			if err != nil {
				return nil, err
			}
		}
		return s.Orchestrator.GetCoverage(ctx, workspace, str(params, "coverageId"), revision, stringsParam(params, "runIds"))
	}
	return nil, errors.New("METHOD_NOT_FOUND")
}
