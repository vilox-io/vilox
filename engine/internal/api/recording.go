package api

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/recording"
	"errors"
)

func (s *Server) recordingOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	service := recording.New(s.Store, s.Authority, s.Orchestrator.SaveDraft)
	service.SDK = s.SDK
	switch r.Method {
	case "recording.start":
		return service.Start(ctx, r.WorkspaceID, p.ID, str(r.Params, "holdId"), str(r.Params, "title"))
	case "recording.status":
		return service.Status(ctx, r.WorkspaceID, p.ID, str(r.Params, "recordingId"))
	case "recording.stop":
		return service.Stop(ctx, r.WorkspaceID, p.ID, str(r.Params, "recordingId"))
	case "recording.input":
		return service.Input(ctx, r.WorkspaceID, p.ID, recording.Request{RecordingID: str(r.Params, "recordingId"), OperationID: str(r.Params, "operationId"), Operation: str(r.Params, "operation"), ObservationID: str(r.Params, "observationId"), Params: object(r.Params, "params")})
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}
