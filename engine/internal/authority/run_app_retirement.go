package authority

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"time"

	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// A sealed Run can have closed its native executor while its frozen target App
// is still alive. The platform App manager does not need that executor; this
// fallback keeps the same Run hold, plan and input ledger and dispatches only
// the exact terminate command once.
func appRetirementCanUsePlatformManager(err error) bool {
	if err == nil {
		return false
	}
	switch errs.CodeOf(err) {
	case "NATIVE_TRANSPORT_NOT_REATTACHED",
		"DEVICE_CONTROL_UNAVAILABLE",
		"DEVICE_CONTROL_UNCONFIRMED",
		"APP_RETIREMENT_SESSION_NOT_READY",
		"APP_RETIREMENT_INPUT_UNCERTAIN",
		"NATIVE_EXECUTION_INTERRUPTED":
		return true
	default:
		return false
	}
}

func (a *Authority) retireRunAppWithPlatformManager(ctx context.Context, workspace, holdID, inputID, app string) (contracts.NativeInput, error) {
	var zero contracts.NativeInput
	if a.AppSources == nil || workspace == "" || holdID == "" || inputID == "" || !providers.ValidAppID(app) {
		return zero, errors.New("APP_RETIREMENT_PLATFORM_MANAGER_UNAVAILABLE")
	}
	hold, device, _, plan, err := a.runAppRetirementManagerOwner(ctx, workspace, holdID, inputID, app)
	if err != nil {
		return zero, err
	}
	if _, ok := a.providers[device.Platform].(providers.AppManager); !ok {
		return zero, errors.New("APP_RETIREMENT_PLATFORM_MANAGER_UNAVAILABLE")
	}
	if device.ActiveInputID != "" && device.ActiveInputID != inputID {
		return zero, errors.New("APP_RETIREMENT_DEVICE_CHANGED")
	}

	var existing contracts.NativeInput
	_, inputErr := a.Store.GetInWorkspace(ctx, "input", inputID, workspace, &existing)
	if inputErr == nil {
		if existing.Settlement == "settled_ok" {
			if err := a.validateRunAppRetirementInput(existing, plan, hold, device); err != nil {
				return existing, err
			}
			return existing, nil
		}
		if err := a.validateRunAppRetirementInput(existing, plan, hold, device); err != nil {
			return existing, err
		}
	} else if !errors.Is(inputErr, store.ErrNotFound) {
		return zero, inputErr
	}

	sourceID := "app_source_" + digest.Hash([]byte(inputID))[:32]
	spec := appsource.Spec{
		SourceID:    sourceID,
		OperationID: inputID,
		WorkspaceID: workspace,
		PrincipalID: plan.RunID,
		HoldID:      hold.HoldID,
		Deadline:    time.Now().Add(a.lifecycleSettle).UTC().Format(time.RFC3339Nano),
		Device:      device,
		Request:     providers.AppRequest{Action: "terminate", AppID: app},
	}
	rawRequest, marshalErr := json.Marshal(spec.Request)
	if marshalErr != nil {
		return zero, marshalErr
	}
	spec.RequestHash = digest.Hash(rawRequest)

	var source appSourceRecord
	sourceRevision, sourceErr := a.Store.GetInWorkspace(ctx, "app_source", sourceID, workspace, &source)
	switch {
	case sourceErr == nil:
		if source.Binding.Spec.SourceID != sourceID || source.Artifact != "" || source.Native != nil {
			return zero, errors.New("APP_RETIREMENT_SOURCE_CHANGED")
		}
		if source.Binding.Spec.RequestHash != "" {
			spec = source.Binding.Spec
		}
	case errors.Is(sourceErr, store.ErrNotFound):
		source = appSourceRecord{Binding: appsource.Binding{Spec: spec}}
		if err := a.Store.Put(ctx, "app_source", sourceID, workspace, source); err != nil {
			return zero, err
		}
		sourceRevision, sourceErr = a.Store.GetInWorkspace(ctx, "app_source", sourceID, workspace, &source)
		if sourceErr != nil {
			return zero, sourceErr
		}
	default:
		return zero, sourceErr
	}
	if source.Binding.Spec.WorkspaceID != workspace || source.Binding.Spec.HoldID != hold.HoldID ||
		source.Binding.Spec.OperationID != inputID || source.Binding.Spec.Request.Action != "terminate" ||
		source.Binding.Spec.Request.AppID != app || source.Binding.Spec.Device.DeviceID != device.DeviceID {
		return zero, errors.New("APP_RETIREMENT_SOURCE_CHANGED")
	}

	if source.Binding.Identity.Process.PID == 0 {
		prepared, prepareErr := a.AppSources.Prepare(ctx, source.Binding.Spec)
		if prepareErr != nil {
			observed, inspectErr := a.AppSources.Inspect(ctx, source.Binding)
			if inspectErr != nil || observed.Journal.Binding.Spec.SourceID != sourceID {
				return zero, errors.Join(prepareErr, inspectErr)
			}
			prepared = observed.Journal.Binding
		}
		if prepared.Spec.SourceID != sourceID {
			return zero, errors.New("APP_RETIREMENT_SOURCE_CHANGED")
		}
		source.Binding = prepared
		if err := a.Store.Batch(ctx, []store.Doc{{
			Kind: "app_source", ID: sourceID, Workspace: workspace, Value: source, Expected: &sourceRevision,
		}}, "run.app_retirement_source_prepared", inputID, nil); err != nil {
			_, _ = a.closeAppSource(context.WithoutCancel(ctx), source.Binding, nil)
			return zero, err
		}
		sourceRevision, err = a.Store.GetInWorkspace(ctx, "app_source", sourceID, workspace, &source)
		if err != nil {
			_, _ = a.closeAppSource(context.WithoutCancel(ctx), source.Binding, nil)
			return zero, err
		}
	}

	snapshot, err := a.AppSources.Inspect(ctx, source.Binding)
	if err != nil {
		return zero, err
	}
	if snapshot.Journal.Result != nil {
		return a.finishRunAppManagerRetirement(ctx, workspace, holdID, inputID, app, source, snapshot)
	}
	switch snapshot.Gate {
	case "permitted", "dispatched":
		if inputErr != nil {
			return zero, errors.New("APP_RETIREMENT_INPUT_NOT_RECORDED")
		}
		return a.awaitRunAppManagerRetirement(ctx, workspace, holdID, inputID, app, source)
	case "closed":
		if inputErr == nil {
			return a.settleRunAppManagerNoEffect(ctx, workspace, hold, device, existing, source)
		}
		if err := a.AppSources.Dispatch(ctx, source.Binding); err != nil {
			return zero, err
		}
	case "prepared":
		if inputErr == nil {
			return a.awaitRunAppManagerRetirement(ctx, workspace, holdID, inputID, app, source)
		}
	default:
		return zero, errors.New("APP_RETIREMENT_SOURCE_GATE_INVALID")
	}

	payload := map[string]any{"app": app}
	payloadHash, err := runAppRetirementPayloadHash(app)
	if err != nil {
		return zero, err
	}
	input := contracts.NativeInput{
		InputID:       inputID,
		OwnerID:       plan.RunID,
		DeviceID:      device.DeviceID,
		Epoch:         hold.Epoch,
		PayloadHash:   payloadHash,
		Operation:     "terminate",
		Payload:       payload,
		StudioState:   "dispatching",
		Settlement:    "running",
		CreatedAt:     store.Now(),
		CertaintyMode: "verified_tool_receipt",
		SessionID:     device.SessionID,
		HoldID:        hold.HoldID,
	}

	lock := a.lane(device.DeviceID)
	if err := lock.LockContext(ctx); err != nil {
		return zero, err
	}
	current, err := a.Device(ctx, device.DeviceID)
	if err == nil {
		currentHold, holdErr := a.Hold(ctx, hold.HoldID, workspace)
		if holdErr != nil {
			err = holdErr
		} else if currentHold.OwnerKind != "run" || currentHold.OwnerID != plan.RunID ||
			(currentHold.State != "active" && currentHold.State != "offline_hold" && currentHold.State != "needs_attention") ||
			current.HoldID != hold.HoldID || current.Epoch != hold.Epoch || current.SessionID != hold.SessionID ||
			current.PlatformIdentityRef != device.PlatformIdentityRef || current.BootIdentity != device.BootIdentity ||
			current.DebugTarget != device.DebugTarget || current.ActiveInputID != "" && current.ActiveInputID != inputID {
			err = errors.New("APP_RETIREMENT_DEVICE_CHANGED")
		}
	}
	if err == nil {
		var prior contracts.NativeInput
		_, priorErr := a.Store.GetInWorkspace(ctx, "input", inputID, workspace, &prior)
		if priorErr == nil {
			err = errors.New("APP_RETIREMENT_INPUT_ALREADY_RECORDED")
		} else if !errors.Is(priorErr, store.ErrNotFound) {
			err = priorErr
		}
	}
	var scope inputScope
	inputCommitted := false
	if err == nil {
		scope, err = a.appRetirementPolicy(ctx, workspace, "", inputID, "terminate", "", payload, hold, current)
	}
	if err == nil {
		current.NativeSequence++
		input.Sequence = strconv.FormatInt(current.NativeSequence, 10)
		scope.guards = append(scope.guards, store.Doc{
			Kind: "app_source", ID: sourceID, Workspace: workspace, Expected: &sourceRevision, ReadOnly: true,
		})
		err = a.commitInputAdmission(ctx, &scope, current.DeviceID, []store.Doc{
			{Kind: "input", ID: inputID, Workspace: workspace, Value: input, CreateOnly: true},
		}, "run.app_retirement_dispatch_intent", inputID)
		inputCommitted = err == nil
		if err == nil {
			current.ActiveInputID = inputID
			err = a.commitInputAdmission(ctx, &scope, current.DeviceID, []store.Doc{
				{Kind: "device", ID: current.DeviceID, Value: current},
			}, "run.app_retirement_dispatching", inputID)
		}
		device = current
	}
	lock.Unlock()
	if err != nil {
		if inputCommitted {
			var recorded contracts.NativeInput
			if _, readErr := a.Store.GetInWorkspace(ctx, "input", inputID, workspace, &recorded); readErr == nil && recorded.Settlement == "running" {
				input, _ = a.uncertainLocked(workspace, recorded)
			}
		}
		_, _ = a.closeAppSource(context.WithoutCancel(ctx), source.Binding, nil)
		return input, err
	}

	if err := a.AppSources.Dispatch(ctx, source.Binding); err != nil {
		uncertain, _ := a.uncertainLocked(workspace, input)
		return uncertain, err
	}
	return a.awaitRunAppManagerRetirement(ctx, workspace, holdID, inputID, app, source)
}

func (a *Authority) runAppRetirementManagerOwner(ctx context.Context, workspace, holdID, inputID, app string) (contracts.Hold, contracts.Device, contracts.Run, lifecycle.AppRetirement, error) {
	var hold contracts.Hold
	var device contracts.Device
	var run contracts.Run
	var plan lifecycle.AppRetirement
	if _, err := a.Store.GetInWorkspace(ctx, "hold", holdID, workspace, &hold); err != nil {
		return hold, device, run, plan, err
	}
	if hold.OwnerKind != "run" || hold.OwnerID == "" || (hold.State != "active" && hold.State != "offline_hold" && hold.State != "needs_attention") {
		return hold, device, run, plan, errors.New("APP_RETIREMENT_OWNER_CHANGED")
	}
	if _, err := a.Store.Get(ctx, "device", hold.DeviceID, &device); err != nil {
		return hold, device, run, plan, err
	}
	if _, err := a.Store.GetInWorkspace(ctx, "run", hold.OwnerID, workspace, &run); err != nil {
		return hold, device, run, plan, err
	}
	if _, err := a.Store.GetInWorkspace(ctx, "app_retirement", holdID, workspace, &plan); err != nil {
		return hold, device, run, plan, err
	}
	if plan.WorkspaceID != workspace || plan.RunID != run.RunID || plan.DeviceID != device.DeviceID ||
		plan.HoldID != holdID || plan.InputID != inputID || plan.AppID != app ||
		run.DefinitionHash != plan.DefinitionHash || !containsString(run.DeviceIDs, device.DeviceID) ||
		device.HoldID != holdID || device.Epoch != hold.Epoch ||
		device.SessionID != hold.SessionID || device.Fenced != true {
		return hold, device, run, plan, errors.New("APP_RETIREMENT_OWNER_UNCONFIRMED")
	}
	return hold, device, run, plan, nil
}

func (a *Authority) validateRunAppRetirementInput(input contracts.NativeInput, plan lifecycle.AppRetirement, hold contracts.Hold, device contracts.Device) error {
	payload, _ := input.Payload.(map[string]any)
	if input.InputID != plan.InputID || input.OwnerID != plan.RunID || input.DeviceID != plan.DeviceID ||
		input.HoldID != hold.HoldID || input.Epoch != hold.Epoch || input.SessionID != device.SessionID ||
		input.Operation != "terminate" || payload["app"] != plan.AppID ||
		input.CertaintyMode != "verified_tool_receipt" {
		return fmt.Errorf("APP_RETIREMENT_INPUT_CHANGED inputId=%v/%v owner=%v/%v device=%v/%v hold=%v/%v epoch=%v/%v session=%v/%v op=%v app=%v/%v mode=%v",
			input.InputID, plan.InputID, input.OwnerID, plan.RunID, input.DeviceID, plan.DeviceID,
			input.HoldID, hold.HoldID, input.Epoch, hold.Epoch, input.SessionID, device.SessionID,
			input.Operation, payload["app"], plan.AppID, input.CertaintyMode)
	}
	expectedHash, err := runAppRetirementPayloadHash(plan.AppID)
	if err != nil || input.PayloadHash != expectedHash {
		return fmt.Errorf("APP_RETIREMENT_INPUT_CHANGED payloadHash=%v/%v err=%v", input.PayloadHash, expectedHash, err)
	}
	return nil
}

func runAppRetirementPayloadHash(app string) (string, error) {
	identity := map[string]any{
		"operation":     "terminate",
		"params":        map[string]any{"app": app},
		"observationId": "",
	}
	raw, err := json.Marshal(identity)
	if err != nil {
		return "", err
	}
	return digest.Hash(raw), nil
}

func (a *Authority) awaitRunAppManagerRetirement(ctx context.Context, workspace, holdID, inputID, app string, source appSourceRecord) (contracts.NativeInput, error) {
	delay := 25 * time.Millisecond
	for {
		snapshot, err := a.AppSources.Inspect(ctx, source.Binding)
		if err != nil {
			return contracts.NativeInput{}, err
		}
		if snapshot.Journal.Result != nil || snapshot.Closed {
			return a.finishRunAppManagerRetirement(ctx, workspace, holdID, inputID, app, source, snapshot)
		}
		if err := ctx.Err(); err != nil {
			var interrupted contracts.NativeInput
			if _, readErr := a.Store.GetInWorkspace(ctx, "input", inputID, workspace, &interrupted); readErr == nil && interrupted.Settlement == "running" {
				interrupted, _ = a.uncertainLocked(workspace, interrupted)
			}
			return interrupted, err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			continue
		case <-timer.C:
		}
		delay = min(delay*2, 250*time.Millisecond)
	}
}

func (a *Authority) finishRunAppManagerRetirement(ctx context.Context, workspace, holdID, inputID, app string, source appSourceRecord, snapshot appsource.Snapshot) (contracts.NativeInput, error) {
	var input contracts.NativeInput
	if _, err := a.Store.GetInWorkspace(ctx, "input", inputID, workspace, &input); err != nil {
		return input, err
	}
	hold, device, _, plan, err := a.runAppRetirementManagerOwner(ctx, workspace, holdID, inputID, app)
	if err != nil {
		return input, err
	}
	if err := a.validateRunAppRetirementInput(input, plan, hold, device); err != nil {
		return input, err
	}
	if !reflect.DeepEqual(snapshot.Journal.Binding, source.Binding) {
		return input, errors.New("APP_RETIREMENT_SOURCE_CHANGED")
	}
	result := snapshot.Journal.Result
	if result == nil || result.Outcome == "unknown" || result.Proof == "" || result.At == "" {
		return a.uncertainLocked(workspace, input)
	}
	closed, err := a.closeAppSource(ctx, source.Binding, nil)
	if err != nil || !closed.Closed {
		return a.uncertainLocked(workspace, input)
	}
	outcome := ""
	switch result.Outcome {
	case "settled_ok":
		outcome = "native_settled_ok"
	case "settled_error":
		outcome = "native_settled_error"
	case "rejected_before_effect":
		outcome = "rejected_before_effect"
	default:
		return a.uncertainLocked(workspace, input)
	}
	receipt := contracts.Receipt{
		InputID: input.InputID, PayloadHash: input.PayloadHash, Epoch: input.Epoch,
		Seq: input.Sequence, Outcome: outcome, Source: "verified_tool_receipt",
		TerminalBasis: result.Proof, At: result.At, SessionID: input.SessionID,
	}
	dispatch := &inputDispatch{
		admission: &inputAdmission{authority: a, workspace: workspace},
		holder:    hold,
		device:    device,
		input:     input,
	}
	settled, err := dispatch.settle(ctx, contracts.NativeExecutionReply{}, receipt, nil, nil)
	if err != nil {
		return settled, err
	}
	if settled.Settlement != "settled_ok" && settled.Settlement != "settled_error" && settled.Settlement != "rejected_before_effect" {
		return settled, errors.New("APP_RETIREMENT_TERMINATION_UNCONFIRMED")
	}
	return settled, nil
}

func (a *Authority) settleRunAppManagerNoEffect(ctx context.Context, workspace string, hold contracts.Hold, device contracts.Device, input contracts.NativeInput, source appSourceRecord) (contracts.NativeInput, error) {
	closed, err := a.closeAppSource(ctx, source.Binding, nil)
	if err != nil || !closed.Closed {
		return input, errors.Join(errors.New("APP_RETIREMENT_SOURCE_CLOSURE_UNCONFIRMED"), err)
	}
	return a.settleUnsentAdmission(ctx, workspace, input, device, errors.New("APP_RETIREMENT_SOURCE_CLOSED_BEFORE_DISPATCH"))
}
