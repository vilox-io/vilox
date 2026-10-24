package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/providers"
)

type reconcileStage uint8

const (
	reconcileReattach reconcileStage = iota
	reconcileStop
	reconcileJournal
)

// Public recovery diagnostics identify only the failed boundary. Transport
// errors may contain endpoints or input material; retain them only as causes.
type reconcileError struct {
	stage reconcileStage
	cause error
}

func (e *reconcileError) Error() string {
	switch e.stage {
	case reconcileReattach:
		return "INPUT_RECONCILE_REATTACH_FAILED"
	case reconcileStop:
		return "INPUT_RECONCILE_STOP_FAILED"
	case reconcileJournal:
		return "INPUT_RECONCILE_JOURNAL_FAILED"
	default:
		return "INPUT_RECONCILE_FAILED"
	}
}
func (e *reconcileError) Unwrap() error { return e.cause }

func (s *Server) deviceOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	if strings.HasPrefix(r.Method, "device.app.") {
		return s.appOperation(ctx, p, r)
	}
	x := r.Params
	ws := r.WorkspaceID
	switch r.Method {
	case "device.candidates":
		return s.Store.List(ctx, "discovery_candidate", "")
	case "media.open":
		return s.Media.Open(ctx, p.ID, ws, str(x, "deviceId"), str(x, "mode"))
	case "media.close":
		return map[string]any{"closed": true}, s.Media.Stop(p.ID, ws, str(x, "sessionId"))
	case "device.list":
		return s.Authority.List(ctx, boolean(x, "refresh"))
	case "device.readiness", "device.diagnostics":
		d, e := s.Authority.Device(ctx, str(x, "deviceId"))
		return d, e
	case "device.connectWireless":
		return s.Authority.ConnectWireless(ctx, ws, str(x, "deviceId"), providers.WirelessRequest{Address: str(x, "address"), PairAddress: str(x, "pairAddress"), PairCode: str(x, "pairCode")})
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
		return s.Authority.Prepare(ctx, str(x, "deviceId"), providers.Preparation{WorkspaceID: ws, Artifact: str(x, "artifact"), TestArtifact: str(x, "testArtifact"), TeamID: str(x, "teamId"), Transport: str(x, "transport")})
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
		if err := s.Authority.CloseWebDevice(ctx, ws, h.OwnerID, h.DeviceID); err != nil {
			return nil, err
		}
		return map[string]any{"closed": true}, s.Authority.Release(ctx, ws, h.HoldID)
	case "manual.stop":
		device := str(x, "deviceId")
		return map[string]any{"requested": true, "nativeStopped": false}, s.Authority.StopManual(ctx, ws, device, str(x, "holdId"), p.ID)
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
			return s.Authority.Observe(ctx, ws, hold)
		}
		switch r.Method {
		case "manual.wait":
			request, err := decodeParams[contracts.NativeWaitRequest](x["request"])
			if err != nil {
				return nil, err
			}
			return s.Authority.WaitNative(ctx, ws, hold, "", request)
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
			if outcome.Status == "input_uncertain" {
				stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = s.Authority.StopManual(stopCtx, ws, h.DeviceID, h.HoldID, p.ID)
				cancel()
			}
			return outcome, err
		}
		return s.manualInput(ctx, p, ws, h, x)
	case "input.reconcile":
		device := str(x, "deviceId")
		d, e := s.Authority.Device(ctx, device)
		if e != nil {
			return nil, e
		}
		if d.HoldID != "" {
			hold, holdErr := s.Authority.Hold(ctx, d.HoldID, ws)
			if holdErr != nil {
				return nil, holdErr
			}
			if hold.OwnerKind == "run" {
				e = s.Orchestrator.ReconcileRunDevice(ctx, ws, d, hold)
				var recovery *orchestrator.RunDeviceReconcileError
				if errors.As(e, &recovery) {
					stage := reconcileReattach
					switch recovery.Stage {
					case orchestrator.RunDeviceStop:
						stage = reconcileStop
					case orchestrator.RunDeviceJournal:
						stage = reconcileJournal
					}
					e = &reconcileError{stage: stage, cause: recovery}
				}
				return map[string]any{"reconciled": e == nil}, e
			}
			if _, e = s.Authority.Hold(ctx, d.HoldID, ws); e != nil {
				return nil, e
			}
		}
		if d, e = s.Authority.Reattach(ctx, ws, d); e != nil {
			return nil, &reconcileError{stage: reconcileReattach, cause: e}
		}
		if d, e = s.Authority.Stop(ctx, ws, d); e != nil {
			return nil, &reconcileError{stage: reconcileStop, cause: e}
		}
		if e = s.Authority.Reconcile(ctx, ws, d); e != nil {
			return nil, &reconcileError{stage: reconcileJournal, cause: e}
		}
		return map[string]any{"reconciled": true}, nil
	case "input.status":
		var input contracts.NativeInput
		_, err := s.Store.GetInWorkspace(ctx, "input", str(x, "inputId"), ws, &input)
		return input, err
	case "input.recoverBoot":
		return s.Authority.RecoverBoot(ctx, ws, str(x, "deviceId"), providers.Preparation{Artifact: str(x, "artifact"), TestArtifact: str(x, "testArtifact"), TeamID: str(x, "teamId"), WorkspaceID: ws})
	case "input.planRuntimeRecovery":
		return s.Authority.PlanRuntimeRecovery(ctx, ws, str(x, "deviceId"), providers.Preparation{Artifact: str(x, "artifact"), TestArtifact: str(x, "testArtifact"), TeamID: str(x, "teamId"), WorkspaceID: ws}, authority.RuntimeRecoveryRequest{Subject: str(x, "subject"), PreparationID: str(x, "preparationId"), RoundID: str(x, "roundId"), RetryPreparationID: str(x, "retryPreparationId")})
	case "input.recoverRuntime":
		return s.Authority.RecoverRuntime(ctx, ws, str(x, "intentId"), str(x, "roundId"))
	case "input.cancelRuntimeRecoveryPlan":
		return s.Authority.CancelRuntimeRecoveryPlan(ctx, ws, str(x, "intentId"), str(x, "roundId"))
	case "input.attest":
		return s.Authority.Attest(ctx, ws, str(x, "deviceId"), p.ID, str(x, "note"), stringsParam(x, "choices"))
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
	params["app"] = target
	op := str(x, "operation")
	obsID := str(x, "observationId")

	result, e := s.Authority.Input(ctx, ws, h.HoldID, "", str(x, "inputId"), op, params, obsID)
	if e != nil {
		var unknown *authority.Error
		if errors.As(e, &unknown) && unknown.Code == "INPUT_UNCERTAIN" {
			stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.Authority.StopOwned(stop, ws, h)
			cancel()
		}
	}
	return result, e
}
