package api

import (
	"context"
	"errors"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/errs"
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

type webInputOutcomeError struct {
	code       string
	cause      error
	facts      map[string]any
	input      contracts.NativeInput
	inputValid bool
	receipt    contracts.Receipt
}

func (e webInputOutcomeError) Error() string { return e.code }
func (e webInputOutcomeError) Unwrap() error { return e.cause }

func (e webInputOutcomeError) OutcomeData() any {
	data := make(map[string]any, len(e.facts)+2)
	for key, value := range e.facts {
		data[key] = value
	}
	if e.receipt.InputID != "" {
		data["receipt"] = e.receipt
	}
	if e.inputValid {
		data["input"] = e.input
	}
	return data
}

func webInputFactMap(outcome, status string, partial bool, effect, code string, sent bool) map[string]any {
	return map[string]any{
		"outcome": outcome,
		"status":  status,
		"partial": partial,
		"effect":  effect,
		"code":    code,
		"sent":    sent,
	}
}

func webInputOutcome(receipt contracts.Receipt, sent bool, validReceipt bool) (outcome, status string) {
	if !validReceipt {
		if sent {
			return "unknown", ""
		}
		return "rejected_before_effect", ""
	}
	switch receipt.Outcome {
	case "native_settled_ok", "settled_ok":
		if !receipt.Partial {
			return "applied", "completed"
		}
	case "rejected_before_effect":
		if !receipt.Partial {
			return "rejected_before_effect", "rejected"
		}
	}
	return "unknown", "interrupted"
}

func webSettlement(outcome string, sent bool) string {
	if outcome == "rejected_before_effect" && !sent {
		return "not_sent"
	}
	switch outcome {
	case "applied":
		return "settled_ok"
	case "rejected_before_effect":
		return "rejected_before_effect"
	default:
		return "interrupted"
	}
}

func buildAgentWebInput(command contracts.NativeCommand, device contracts.Device, owner, method string, receipt contracts.Receipt, started string, partial bool, outcome string, sent bool, errorCode string) (contracts.NativeInput, bool) {
	input := contracts.NativeInput{
		InputID:       command.RequestID,
		OwnerID:       owner,
		DeviceID:      device.DeviceID,
		Epoch:         device.Epoch,
		PayloadHash:   receipt.PayloadHash,
		Operation:     method,
		Payload:       command.Params,
		StudioState:   "dispatching",
		Settlement:    webSettlement(outcome, sent),
		Partial:       partial,
		CreatedAt:     started,
		CertaintyMode: "verified_tool_receipt",
		Sequence:      command.Sequence,
		SessionID:     device.SessionID,
		ErrorCode:     errorCode,
		FinishedAt:    store.Now(),
	}
	if contracts.Validate("Receipt", receipt) == nil {
		input.Receipt = receipt
	}
	if err := contracts.Validate("NativeInput", input); err != nil {
		return contracts.NativeInput{}, false
	}
	return input, true
}

func webDispatchPartial(receipt contracts.Receipt, err error) bool {
	partial := receipt.Partial
	var dispatched *webview.DispatchError
	if errors.As(err, &dispatched) && dispatched.Code == "WEBVIEW_SCROLL_PARTIALLY_COMPLETED" {
		partial = true
	}
	return partial
}

func webInputErrorCode(err error) string {
	var dispatched *webview.DispatchError
	if errors.As(err, &dispatched) && dispatched.Code != "" {
		return dispatched.Code
	}
	if code := errs.CodeOf(err); code != "" {
		return code
	}
	return "WEB_INPUT_FAILED"
}

func webInputFailure(input contracts.NativeInput, inputValid bool, receipt contracts.Receipt, outcome, status string, partial bool, sent bool, code string, cause error) error {
	return webInputOutcomeError{
		code:       code,
		cause:      cause,
		facts:      webInputFactMap(outcome, status, partial, "", code, sent),
		input:      input,
		inputValid: inputValid,
		receipt:    receipt,
	}
}

func (s *Server) agentWebInput(ctx context.Context, manager *webview.Manager, device contracts.Device, anchor webview.NativeAnchor, owner, app, method string, params map[string]any) (map[string]any, error) {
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
		return nil, err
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
		sent := webview.WasSent(err)
		outcome, status := webInputOutcome(receipt, sent, false)
		partial := webDispatchPartial(receipt, err)
		code := webInputErrorCode(err)
		input, inputValid := buildAgentWebInput(command, device, owner, method, receipt, started, partial, outcome, sent, code)
		return nil, webInputFailure(input, inputValid, receipt, outcome, status, partial, sent, code, err)
	}
	if err := validateAgentWebReceipt(receipt, command, device); err != nil {
		outcome, status := webInputOutcome(receipt, true, false)
		partial := receipt.Partial
		input, inputValid := buildAgentWebInput(command, device, owner, method, receipt, started, partial, outcome, true, "WEB_INPUT_RECEIPT_INVALID")
		return nil, webInputFailure(input, inputValid, receipt, outcome, status, partial, true, "WEB_INPUT_RECEIPT_INVALID", err)
	}
	outcome, status := webInputOutcome(receipt, true, true)
	partial := receipt.Partial
	errorCode := ""
	if outcome == "rejected_before_effect" {
		errorCode = "INPUT_REJECTED"
	} else if outcome == "unknown" {
		errorCode = "WEB_INPUT_OUTCOME_UNKNOWN"
	}
	input, inputValid := buildAgentWebInput(command, device, owner, method, receipt, started, partial, outcome, true, errorCode)
	if !inputValid {
		return nil, webInputFailure(input, false, receipt, outcome, status, partial, true, "WEB_INPUT_CONTRACT_INVALID", errors.New("WEB_INPUT_CONTRACT_INVALID"))
	}
	facts := webInputFactMap(outcome, status, partial, "", errorCode, true)
	if outcome != "applied" {
		return nil, webInputFailure(input, true, receipt, outcome, status, partial, true, errorCode, errors.New(errorCode))
	}
	result := map[string]any{"ok": true, "input": input, "receipt": receipt}
	for key, value := range facts {
		result[key] = value
	}
	return result, nil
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
