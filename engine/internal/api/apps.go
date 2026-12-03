package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/providers"
)

type appOperationError struct {
	operationID string
	state       string
	code        string
	detail      string
}

func (e *appOperationError) Error() string {
	if e.code != "" {
		return e.code
	}
	return "APP_OPERATION_FAILED"
}

// Only ManageApp's explicit no-operation return can establish this boundary.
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
	}
	// The original API request is also the stable management operation locator.
	// A disconnected caller can derive it; no retry is needed to manufacture a
	// new device effect.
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
		code := errs.CodeOf(err)
		if code == "" {
			code = "APP_OPERATION_FAILED"
		}
		return nil, &appOperationError{operationID: id, state: op.State, code: code, detail: err.Error()}
	}
	return op, err
}
