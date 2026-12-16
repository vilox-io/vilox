package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/webview"
)

func (s *Server) agentWeb(ctx context.Context, workspace, owner, deviceID, app, method string, params map[string]any) (any, error) {
	switch method {
	case "web.targets", "web.bind", "web.inspect", "web.click", "web.fill", "web.scroll":
	default:
		return nil, errors.New("UNKNOWN_WEBVIEW_OPERATION")
	}
	if s.Orchestrator == nil || s.Orchestrator.WebViews == nil {
		return nil, errors.New("WEBVIEW_UNAVAILABLE")
	}
	debugPort, err := agentWebDebugPort(params)
	if err != nil {
		return nil, err
	}
	scope := webview.Scope{
		WorkspaceID: workspace,
		HoldID:      owner,
		OwnerID:     owner,
		OwnerScope:  "manual",
		App:         app,
		DebugPort:   debugPort,
	}
	manager := s.Orchestrator.WebViews
	var result any
	err = s.Authority.WithAgentWeb(ctx, workspace, owner, deviceID, app, func(device contracts.Device, anchor webview.NativeAnchor) error {
		switch method {
		case "web.targets":
			targets, callErr := manager.Targets(ctx, scope, device, anchor)
			if callErr != nil {
				return callErr
			}
			result = targets
			return nil
		case "web.bind":
			request, decodeErr := decodeParams[contracts.WebBindRequest](params)
			if decodeErr != nil {
				return decodeErr
			}
			binding, callErr := manager.BindCurrent(ctx, scope, device, anchor, request)
			if callErr != nil {
				return callErr
			}
			result = binding
			return nil
		case "web.inspect":
			request, decodeErr := decodeParams[contracts.WebInspectRequest](params)
			if decodeErr != nil {
				return decodeErr
			}
			inspection, callErr := manager.Inspect(ctx, scope, device, anchor, request)
			if callErr != nil {
				return callErr
			}
			result = inspection
			return nil
		default:
			input, callErr := s.agentWebInput(ctx, manager, device, anchor, owner, app, method, params)
			if callErr != nil {
				return callErr
			}
			result = input
			return nil
		}
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func agentWebDebugPort(params map[string]any) (int, error) {
	raw, exists := params["debugPort"]
	if !exists || raw == nil {
		return 0, nil
	}
	port, ok := contracts.JSONInteger(raw)
	if !ok || port != 0 && (port < 1025 || port > 65535) {
		return 0, errors.New("WEBVIEW_PORT_INVALID")
	}
	return int(port), nil
}

func (s *Server) agentWebInput(ctx context.Context, manager *webview.Manager, device contracts.Device, anchor webview.NativeAnchor, owner, app, method string, params map[string]any) (contracts.NativeInput, error) {
	wire := map[string]any{
		"app":       app,
		"contextId": params["contextId"],
		"captureId": params["captureId"],
		"selector":  params["selector"],
	}
	if method == "web.fill" {
		wire["text"] = params["text"]
	}
	sequence, err := s.Authority.NextNativeSequence(device.DeviceID)
	if err != nil {
		return contracts.NativeInput{}, err
	}
	actionCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	command := contracts.NativeCommand{
		ProtocolVersion: contracts.NativeProtocolVersion,
		RequestID:       store.ID("input"),
		SessionID:       device.SessionID,
		Sequence:        sequence,
		Operation:       method,
		Params:          wire,
		TimeoutMs:       15000,
	}
	started := store.Now()
	receipt, err := manager.Execute(actionCtx, device, command, anchor)
	if err != nil {
		if webview.WasSent(err) {
			return contracts.NativeInput{}, fmt.Errorf("WEB_INPUT_OUTCOME_UNKNOWN: %w", err)
		}
		return contracts.NativeInput{}, err
	}
	if err := validateAgentWebReceipt(receipt, command, device); err != nil {
		return contracts.NativeInput{}, err
	}
	switch {
	case receipt.Outcome == "native_settled_ok" && !receipt.Partial:
		input := contracts.NativeInput{
			InputID:       command.RequestID,
			OwnerID:       owner,
			DeviceID:      device.DeviceID,
			Epoch:         device.Epoch,
			PayloadHash:   receipt.PayloadHash,
			Operation:     method,
			Payload:       command.Params,
			StudioState:   "dispatching",
			Settlement:    "settled_ok",
			CreatedAt:     started,
			Receipt:       receipt,
			CertaintyMode: "verified_tool_receipt",
			Sequence:      command.Sequence,
			SessionID:     device.SessionID,
			FinishedAt:    store.Now(),
		}
		if err := contracts.Validate("NativeInput", input); err != nil {
			return contracts.NativeInput{}, errors.New("WEB_INPUT_CONTRACT_INVALID")
		}
		return input, nil
	case receipt.Outcome == "rejected_before_effect" && !receipt.Partial:
		return contracts.NativeInput{}, errors.New("INPUT_REJECTED")
	default:
		return contracts.NativeInput{}, errors.New("WEB_INPUT_OUTCOME_UNKNOWN")
	}
}

func validateAgentWebReceipt(receipt contracts.Receipt, command contracts.NativeCommand, device contracts.Device) error {
	if err := contracts.Validate("Receipt", receipt); err != nil {
		return errors.New("WEB_INPUT_RECEIPT_INVALID")
	}
	if receipt.InputID != command.RequestID ||
		receipt.Epoch != device.Epoch ||
		receipt.SessionID != device.SessionID ||
		receipt.Source != "verified_tool_receipt" ||
		receipt.At == "" ||
		receipt.Seq != "" && receipt.Seq != command.Sequence {
		return errors.New("WEB_INPUT_RECEIPT_INVALID")
	}
	return nil
}
