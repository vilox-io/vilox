package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (s *Server) deviceOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	if strings.HasPrefix(r.Method, "device.wireless.") {
		return s.wirelessDebugOperation(ctx, r)
	}
	if strings.HasPrefix(r.Method, "device.executorReplacement.") {
		return s.executorReplacementOperation(ctx, p, r)
	}
	if strings.HasPrefix(r.Method, "device.route.") {
		return s.deviceRouteOperation(ctx, r)
	}
	if strings.HasPrefix(r.Method, "device.app.sdk.") {
		return s.appSDKOperation(ctx, p, r)
	}
	if strings.HasPrefix(r.Method, "device.app.") {
		return s.appOperation(ctx, p, r)
	}
	x := r.Params
	ws := r.WorkspaceID
	switch r.Method {
	case "input.get":
		var input contracts.NativeInput
		if _, err := s.Store.GetInWorkspace(ctx, "input", str(x, "inputId"), ws, &input); err != nil {
			return nil, err
		}
		return input, nil
	case "input.reconcile":
		waitMs, _ := contracts.JSONInteger(x["waitMs"])
		return s.Authority.ReconcileInput(ctx, ws, p.ID, str(x, "inputId"), waitMs)
	case "device.candidates":
		return s.Store.List(ctx, "discovery_candidate", "")
	case "media.open":
		return s.Media.Open(ctx, p.ID, ws, str(x, "deviceId"), str(x, "mode"))
	case "media.close":
		return map[string]any{"closed": true}, s.Media.Stop(p.ID, ws, str(x, "sessionId"))
	case "device.list":
		devices, err := s.Authority.List(ctx, boolean(x, "refresh"), stringsParam(x, "deviceIds")...)
		if err != nil {
			return nil, err
		}
		present := devices[:0]
		for _, device := range devices {
			if device.Presence.Status == "present" {
				present = append(present, device)
			}
		}
		return present, nil
	case "device.readiness", "device.diagnostics":
		d, e := s.Authority.Device(ctx, str(x, "deviceId"))
		return d, e
	case "device.connection.switchWireless":
		return s.Authority.ConnectWireless(ctx, ws, str(x, "deviceId"))
	case "device.reattach":
		d, err := s.Authority.Device(ctx, str(x, "deviceId"))
		if err != nil {
			return nil, err
		}
		return s.Authority.Reattach(ctx, ws, d)
	case "device.preparations":
		return s.Authority.Preparations(ctx, ws, str(x, "deviceId"))
	case "device.closePreparationResources":
		return s.Authority.ClosePreparationResources(ctx, ws, str(x, "preparationId"))
	case "device.prepare":
		prepared, err := s.Authority.Prepare(ctx, str(x, "deviceId"), providers.Preparation{WorkspaceID: ws, Artifact: str(x, "artifact"), TestArtifact: str(x, "testArtifact"), TeamID: str(x, "teamId"), Transport: str(x, "transport")})
		if err != nil {
			return nil, err
		}
		return prepared.Device, nil
	case "device.alias":
		return s.Authority.SetAlias(ctx, str(x, "deviceId"), str(x, "alias"))
	case "manual.open":
		return s.Authority.Acquire(ctx, ws, str(x, "deviceId"), p.ID, "manual")
	case "manual.renew":
		return map[string]any{"renewed": true}, s.Authority.Renew(ctx, ws, str(x, "holdId"), p.ID)
	case "manual.close":
		h, e := s.Authority.Hold(ctx, str(x, "holdId"), ws)
		if e != nil {
			return nil, e
		}
		if h.PrincipalID != p.ID {
			return nil, errors.New("FORBIDDEN")
		}
		if s.SDK != nil {
			if err := s.SDK.CloseHold(ctx, ws, h.HoldID); err != nil {
				return nil, err
			}
		}
		if err := s.Authority.CloseWebDevice(ctx, ws, h.OwnerID, h.DeviceID); err != nil {
			return nil, err
		}
		return map[string]any{"closed": true}, s.Authority.Release(ctx, ws, h.HoldID)
	case "manual.stop":
		device := str(x, "deviceId")
		err := s.Authority.StopManual(ctx, ws, device, str(x, "holdId"), p.ID)
		if err == nil && s.SDK != nil {
			err = s.SDK.CloseHold(ctx, ws, str(x, "holdId"))
		}
		return map[string]any{"requested": true, "nativeStopped": false}, err
	case "manual.observe", "manual.input", "manual.wait", "manual.action", "manual.scroll", "manual.collect":
		hold := str(x, "holdId")
		h, e := s.Authority.Hold(ctx, hold, ws)
		if e != nil {
			return nil, e
		}
		if h.PrincipalID != p.ID {
			return nil, errors.New("FORBIDDEN")
		}
		if r.Method == "manual.observe" {
			projection := str(x, "projection")
			if projection == "" {
				projection = contracts.ObserveCombined
			}
			return s.Authority.Observe(ctx, ws, hold, projection, providers.CaptureOptions{Keyboard: true})
		}
		switch r.Method {
		case "manual.wait":
			request, err := decodeParams[contracts.NativeWaitRequest](x["request"])
			if err != nil {
				return nil, err
			}
			result, err := s.Authority.WaitNative(ctx, ws, hold, "", request)
			// Code is set only after entering the wait; earlier admission errors
			// must remain API errors rather than unavailable wait results.
			if result.Code != "" {
				return result, nil
			}
			return result, err
		case "manual.action", "manual.scroll", "manual.collect":
			var outcome contracts.NativeOperationOutcome
			var err error
			switch r.Method {
			case "manual.action":
				request, decodeErr := decodeParams[contracts.NativeActionRequest](x["request"])
				if decodeErr != nil {
					return nil, decodeErr
				}
				outcome, err = s.Authority.ActionNative(ctx, ws, hold, "", request)
			case "manual.scroll":
				request, decodeErr := decodeParams[contracts.NativeScrollRequest](x["request"])
				if decodeErr != nil {
					return nil, decodeErr
				}
				outcome, err = s.Authority.ScrollNative(ctx, ws, hold, "", request)
			case "manual.collect":
				request, decodeErr := decodeParams[contracts.NativeCollectRequest](x["request"])
				if decodeErr != nil {
					return nil, decodeErr
				}
				outcome, err = s.Authority.CollectNative(ctx, ws, hold, "", request)
			}
			if outcome.Status == "interrupted" && outcome.Act == nil {
				stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = s.Authority.StopManual(stopCtx, ws, h.DeviceID, h.HoldID, p.ID)
				cancel()
			}
			return outcome, err
		}
		return s.manualInput(ctx, p, ws, h, x)
	case "device.resetExecution":
		device, err := s.Authority.Device(ctx, str(x, "deviceId"))
		if err != nil {
			return nil, err
		}
		requestedHold := str(x, "holdId")
		if device.HoldID != "" {
			hold, err := s.Authority.Hold(ctx, device.HoldID, ws)
			if err != nil {
				return nil, err
			}
			if hold.OwnerKind == "manual" && hold.PrincipalID != p.ID {
				return nil, errors.New("FORBIDDEN")
			}
			if requestedHold != hold.HoldID {
				return nil, errors.New("DEVICE_EXECUTION_OWNER_CHANGED")
			}
			if hold.OwnerKind == "run" {
				return s.Orchestrator.ResetDeviceExecution(ctx, ws, device, hold)
			}
		} else if requestedHold != "" {
			return nil, errors.New("DEVICE_EXECUTION_OWNER_CHANGED")
		}
		return s.Authority.ResetExecution(ctx, ws, device)
	case "device.operation.get":
		return s.Authority.Operation(ctx, ws, str(x, "operationId"))
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

// Manual input gets the same App scope and persisted authority path as workers.
func (s *Server) manualInput(ctx context.Context, p authz.Principal, ws string, h contracts.Hold, x map[string]any) (any, error) {
	w, e := s.workspace(ctx, ws)
	if e != nil {
		return nil, e
	}
	d, e := s.Authority.Device(ctx, h.DeviceID)
	if e != nil {
		return nil, e
	}
	params := object(x, "params")
	if params == nil {
		params = map[string]any{}
	}
	target := w.Apps[d.Platform]
	if target == "" {
		return nil, errors.New("WORKSPACE_APP_NOT_DECLARED")
	}
	op := str(x, "operation")
	if op != "act" {
		params["app"] = target
	}
	obsID := str(x, "observationId")

	result, e := s.Authority.Input(ctx, ws, h.HoldID, "", str(x, "operationId"), op, params, obsID)
	if e != nil && op != "act" {
		var unknown *authority.Error
		if errors.As(e, &unknown) && unknown.Code == "NATIVE_EXECUTION_INTERRUPTED" {
			stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.Authority.StopOwned(stop, ws, h)
			cancel()
		}
	}
	return authority.OperationInput(ws, result), e
}
