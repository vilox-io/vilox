package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type appOperationError struct {
	operationID string
	state       string
}

func (e *appOperationError) Error() string { return "APP_OPERATION_RESULT_UNCONFIRMED" }

// Only ManageApp's explicit no-operation return can establish this boundary.
// A missing transport response or a failed read after admission cannot.
type appAdmissionError struct{ cause error }

func (e *appAdmissionError) Error() string { return e.cause.Error() }
func (e *appAdmissionError) Unwrap() error { return e.cause }

func (s *Server) appOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	if s.Authority == nil {
		return nil, errors.New("DEVICE_AUTHORITY_UNAVAILABLE")
	}
	switch r.Method {
	case "device.app.list":
		return s.Authority.AppInventory(ctx, str(r.Params, "deviceId"))
	case "device.app.inspect":
		return s.Authority.InspectApp(ctx, str(r.Params, "deviceId"), str(r.Params, "appId"))
	case "device.app.recovery.plan":
		return s.Authority.PlanAppRecovery(ctx, r.WorkspaceID, str(r.Params, "operationId"))
	case "device.app.reconcile":
		return s.Authority.ReconcileApp(ctx, r.WorkspaceID, str(r.Params, "operationId"))
	case "device.app.recovery.execute":
		return s.Authority.ExecuteAppRecovery(ctx, r.WorkspaceID, str(r.Params, "planId"))
	case "device.app.releaseUnknown":
		return s.Authority.ReleaseUnknownApp(ctx, r.WorkspaceID, p.ID, str(r.Params, "operationId"))
	}
	// The original API request is also the stable management operation locator.
	// A disconnected caller can derive it or query request.status; no retry is
	// needed to manufacture a new device effect.
	if r.RequestID == "" {
		return nil, errors.New("REQUEST_ID_REQUIRED")
	}
	sum := sha256.Sum256([]byte(p.ID + "\x00" + r.WorkspaceID + "\x00" + r.RequestID))
	id := "app_" + hex.EncodeToString(sum[:16])
	op, err := s.Authority.ManageApp(ctx, r.WorkspaceID, p.ID, id, str(r.Params, "deviceId"), providers.AppRequest{Action: strings.TrimPrefix(r.Method, "device.app."), AppID: str(r.Params, "appId"), Artifact: str(r.Params, "file"), Ability: str(r.Params, "ability"), Module: str(r.Params, "module"), URL: str(r.Params, "url")})
	if err != nil && op.OperationID == "" {
		return nil, &appAdmissionError{cause: err}
	}
	if err != nil && op.OperationID != "" {
		// Return the durable locator even when cancellation/disk failure prevents
		// saving the final result. Never present the proposed outcome as persisted.
		read, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		state := "unconfirmed"
		if stored, readErr := s.Authority.AppOperation(read, r.WorkspaceID, id); readErr == nil {
			state = stored.State
		}
		return nil, &appOperationError{operationID: id, state: state}
	}
	return op, err
}
