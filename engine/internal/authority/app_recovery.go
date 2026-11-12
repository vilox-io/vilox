package authority

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"syscall"
	"time"

	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type appRecoveryAction struct {
	Plan   contracts.AppRecoveryPlan `json:"plan"`
	Source appSourceRecord           `json:"source"`
	State  string                    `json:"state"`
}

func (a *Authority) appSource(ctx context.Context, op contracts.AppOperation) (appSourceRecord, error) {
	var source appSourceRecord
	if op.SourceID == "" {
		return source, errors.New("APP_ORIGINAL_SOURCE_NOT_RECORDED")
	}
	_, err := a.Store.GetInWorkspace(ctx, "app_source", op.SourceID, op.WorkspaceID, &source)
	if err != nil {
		return source, err
	}
	s := source.Binding.Spec
	if s.SourceID != op.SourceID || s.OperationID != op.OperationID || s.HoldID != op.HoldID || s.PrincipalID != op.PrincipalID || s.WorkspaceID != op.WorkspaceID || s.RequestHash != op.RequestHash || s.Device.DeviceID != op.DeviceID || s.Request.Action != op.Action || s.Deadline != op.Deadline {
		return source, errors.New("APP_ORIGINAL_SOURCE_BINDING_MISMATCH")
	}
	if op.AppID != "" && s.Request.AppID != op.AppID {
		return source, errors.New("APP_ORIGINAL_SOURCE_APP_MISMATCH")
	}
	if source.Native != nil {
		expected := "terminate"
		if op.Action == "launch" {
			expected = "activate"
		}
		if (op.Action != "launch" && op.Action != "terminate") || source.Native.Operation != expected || source.Native.InputID != "app_native_"+op.SourceID || source.Artifact != "" || s.Device.SessionID == "" {
			return source, errors.New("APP_NATIVE_SOURCE_BINDING_MISMATCH")
		}
	}
	return source, nil
}

func (a *Authority) importAppResult(ctx context.Context, op contracts.AppOperation, source appSourceRecord, snapshot appsource.Snapshot) (contracts.AppOperation, error) {
	if !snapshot.Closed || snapshot.Journal.Result == nil || snapshot.Journal.Result.Outcome == "unknown" || !reflect.DeepEqual(snapshot.Journal.Binding.Spec, source.Binding.Spec) {
		return op, errors.New("APP_ORIGINAL_TERMINAL_RESULT_UNCONFIRMED")
	}
	closed, err := a.closeAppSource(ctx, source.Binding, nil)
	if err != nil || !closed.Closed {
		return op, errors.New("APP_ORIGINAL_SOURCE_CLOSURE_UNCONFIRMED")
	}
	return a.applyAppResolution(ctx, op, source, *snapshot.Journal.Result, false)
}

// originalAppFailure reads only the original closed source. Platform adapters
// interpret the exact recorded tool and bytes; a host exit is never a verdict.
func (a *Authority) originalAppFailure(ctx context.Context, op contracts.AppOperation, source appSourceRecord, snapshot appsource.Snapshot) (appsource.Result, error) {
	var zero appsource.Result
	current, err := a.AppOperation(ctx, op.WorkspaceID, op.OperationID)
	if err != nil {
		return zero, err
	}
	if current.SourceID != op.SourceID || current.HoldID != op.HoldID || current.PrincipalID != op.PrincipalID || current.DeviceID != op.DeviceID || current.RequestHash != op.RequestHash || current.Deadline != op.Deadline || current.Action != op.Action || current.AppID != op.AppID ||
		(current.State != "preparing" && current.State != "dispatching" && current.State != "unknown") || (current.Resolution != "" && current.Resolution != "unresolved") {
		return zero, errors.New("APP_OPERATION_SOURCE_CHANGED")
	}
	if err := a.validateAppRecoveryOwner(ctx, op, source); err != nil {
		return zero, err
	}
	if !snapshot.Closed || snapshot.Alive || !reflect.DeepEqual(snapshot.Journal.Binding, source.Binding) || snapshot.Journal.Result == nil || snapshot.Journal.Result.Outcome != "unknown" || snapshot.Retirement != nil || source.Binding.Spec.Retire != nil || len(snapshot.Journal.Commands) != 1 || len(snapshot.Journal.Transactions) != 0 {
		return zero, errors.New("APP_ORIGINAL_FAILURE_SOURCE_UNCONFIRMED")
	}
	command := snapshot.Journal.Commands[0]
	intent, intentErr := time.Parse(time.RFC3339Nano, command.IntentAt)
	finished, finishedErr := time.Parse(time.RFC3339Nano, command.FinishedAt)
	if command.Number != 1 || !command.OutputComplete || !command.ChildrenClosed || command.ExitCode != 0 || command.Signal != "" || command.ErrorCode != "" || intentErr != nil || finishedErr != nil || finished.Before(intent) {
		return zero, errors.New("APP_ORIGINAL_FAILURE_COMMAND_UNCONFIRMED")
	}
	spec := source.Binding.Spec
	switch spec.Request.Action {
	case "install":
		if source.Artifact == "" || !filepath.IsAbs(source.Artifact) || spec.Request.Artifact != source.Artifact {
			return zero, errors.New("APP_ORIGINAL_FAILURE_INTERPRETATION_UNSUPPORTED")
		}
	case "launch":
		if source.Artifact != "" || spec.Request.Artifact != "" {
			return zero, errors.New("APP_ORIGINAL_FAILURE_INTERPRETATION_UNSUPPORTED")
		}
	default:
		return zero, errors.New("APP_ORIGINAL_FAILURE_INTERPRETATION_UNSUPPORTED")
	}
	if snapshot.Resolution != nil {
		return snapshot.Resolution.Result, nil
	}
	p, ok := a.providers[spec.Device.Platform].(providers.AppFailureInterpreter)
	if !ok {
		return zero, errors.New("APP_ORIGINAL_FAILURE_INTERPRETATION_UNSUPPORTED")
	}
	terminal, err := p.InterpretAppFailure(spec.Device, spec.Request, providers.Command{Tool: command.Tool, Args: append([]string(nil), command.Args...)}, command.Stdout, command.Stderr)
	if err != nil {
		return zero, err
	}
	if terminal == nil || terminal.Code == "" || terminal.Proof == "" || !bytes.Equal(terminal.Stdout, command.Stdout) || !bytes.Equal(terminal.Stderr, command.Stderr) {
		return zero, errors.New("APP_ORIGINAL_PLATFORM_FAILURE_UNCONFIRMED")
	}
	return appsource.Result{Outcome: "settled_error", ErrorCode: terminal.Code, Proof: terminal.Proof, At: command.FinishedAt}, nil
}

func (a *Authority) resolveAppFailure(ctx context.Context, op contracts.AppOperation, source appSourceRecord, snapshot appsource.Snapshot) (contracts.AppOperation, error) {
	lock := a.lane(op.DeviceID)
	lock.Lock()
	result, err := a.originalAppFailure(ctx, op, source, snapshot)
	if err == nil {
		closure, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		var closed appsource.Snapshot
		closed, err = a.AppSources.ResolveFailure(closure, source.Binding, snapshot.Journal.Commands[0], result)
		cancel()
		if err == nil && (!closed.Closed || closed.Alive || closed.Gate != "closed" || closed.Resolution == nil || !reflect.DeepEqual(closed.Resolution.Result, result)) {
			err = errors.New("APP_ORIGINAL_FAILURE_CLOSURE_UNCONFIRMED")
		}
	}
	lock.Unlock()
	if err != nil {
		return op, err
	}
	return a.applyAppResolution(ctx, op, source, result, false)
}

func (a *Authority) applyAppResolution(ctx context.Context, op contracts.AppOperation, source appSourceRecord, result appsource.Result, retirement bool) (contracts.AppOperation, error) {
	if result.Proof == "" || result.At == "" {
		return op, errors.New("APP_TERMINAL_PROOF_REQUIRED")
	}
	resolution := ""
	switch result.Outcome {
	case "settled_ok":
		resolution = "terminal_ok"
	case "settled_error":
		resolution = "terminal_error"
	case "rejected_before_effect":
		resolution = "not_dispatched"
	case "retired_effects_unknown":
		if retirement {
			resolution = "retired_effects_unknown"
		}
	}
	if resolution == "" {
		return op, errors.New("APP_TERMINAL_OUTCOME_INVALID")
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	lock := a.lane(op.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	var stored contracts.AppOperation
	or, err := a.Store.GetInWorkspace(persist, "app_operation", op.OperationID, op.WorkspaceID, &stored)
	if err != nil {
		return op, err
	}
	if stored.SourceID != source.Binding.Spec.SourceID || stored.HoldID != source.Binding.Spec.HoldID || stored.RequestHash != source.Binding.Spec.RequestHash || stored.PrincipalID != source.Binding.Spec.PrincipalID {
		return stored, errors.New("APP_OPERATION_SOURCE_CHANGED")
	}
	if stored.ReceiptID != "" && stored.Resolution == resolution {
		return stored, nil
	}
	if stored.State != "preparing" && stored.State != "dispatching" && stored.State != "unknown" {
		return stored, errors.New("APP_OPERATION_STATE_CHANGED")
	}
	var d contracts.Device
	dr, err := a.Store.Get(persist, "device", stored.DeviceID, &d)
	if err != nil {
		return stored, err
	}
	var h contracts.Hold
	hr, err := a.Store.GetInWorkspace(persist, "hold", stored.HoldID, stored.WorkspaceID, &h)
	if err != nil {
		return stored, err
	}
	var closure contracts.ResourceClosure
	cr, err := a.Store.GetInWorkspace(persist, "closure", stored.OperationID, stored.WorkspaceID, &closure)
	if err != nil {
		return stored, err
	}
	if d.HoldID != stored.HoldID || h.OwnerID != stored.OperationID || h.OwnerKind != "management" || (h.State != "active" && h.State != "needs_attention") || !sameRecoveryGeneration(source.Binding.Spec.Device, d) || closure.OwnerID != stored.OperationID || closure.DeviceID != stored.DeviceID || closure.Kind != "app_operation" {
		return stored, errors.New("APP_OPERATION_OWNER_OR_GENERATION_CHANGED")
	}
	if source.Native != nil {
		if d.ActiveInputID != "" {
			return stored, errors.New("APP_NATIVE_INPUT_STILL_ACTIVE")
		}
		var original contracts.NativeInput
		if _, err := a.Store.GetInWorkspace(persist, "input", source.Native.InputID, stored.WorkspaceID, &original); err != nil {
			return stored, err
		}
		proof, err := a.nativeAppInputProof(persist, original, retirement)
		if err != nil {
			return stored, err
		}
		if proof != result.Proof {
			return stored, errors.New("APP_NATIVE_RECEIPT_CHANGED")
		}
	}
	receiptID := "app_receipt_" + source.Binding.Spec.SourceID
	if retirement {
		receiptID = "app_retirement_" + source.Binding.Spec.SourceID
	}
	receipt := appExecutionReceipt{ReceiptID: receiptID, OperationID: stored.OperationID, SourceID: stored.SourceID, WorkspaceID: stored.WorkspaceID, PrincipalID: stored.PrincipalID, DeviceID: stored.DeviceID, HoldID: stored.HoldID, Outcome: result.Outcome, Proof: result.Proof, At: result.At, ErrorCode: result.ErrorCode}
	// Historical uncertainty remains visible. This append-only receipt supplies
	// current resolution without rewriting an unknown action into success.
	if stored.State != "unknown" {
		if retirement {
			stored.State, stored.ErrorCode = "unknown", "APP_EFFECT_UNCONFIRMED"
		} else {
			stored.State, stored.Proof, stored.ErrorCode = result.Outcome, result.Proof, result.ErrorCode
		}
	}
	stored.Resolution, stored.ReceiptID, stored.UpdatedAt = resolution, receiptID, store.Now()
	h.State, h.ReleaseProof = "released", receiptID
	d.HoldID = ""
	closure.Status, closure.ProofRef, closure.Reason = "closed", receiptID, ""
	// Persist the original effect receipt before retiring its last local
	// material. Release remains a separate atomic update after cleanup.
	var priorReceipt appExecutionReceipt
	_, receiptErr := a.Store.GetInWorkspace(persist, "app_execution_receipt", receiptID, stored.WorkspaceID, &priorReceipt)
	if errors.Is(receiptErr, store.ErrNotFound) {
		receiptErr = a.Store.Batch(persist, []store.Doc{{Kind: "app_execution_receipt", ID: receiptID, Workspace: stored.WorkspaceID, Value: receipt, CreateOnly: true}}, "device.app_terminal_recorded", stored.OperationID, nil)
	} else if receiptErr == nil && !reflect.DeepEqual(priorReceipt, receipt) {
		receiptErr = errors.New("APP_TERMINAL_RECEIPT_CHANGED")
	}
	if receiptErr != nil {
		return stored, receiptErr
	}
	if source.Artifact != "" {
		if err := removeAppArtifact(source); err != nil {
			return stored, err
		}
	}
	err = a.Store.Batch(persist, []store.Doc{{Kind: "app_operation", ID: stored.OperationID, Workspace: stored.WorkspaceID, Value: stored, Expected: &or}, {Kind: "hold", ID: h.HoldID, Workspace: stored.WorkspaceID, Value: h, Expected: &hr}, {Kind: "device", ID: d.DeviceID, Value: d, Expected: &dr}, {Kind: "closure", ID: stored.OperationID, Workspace: stored.WorkspaceID, Value: closure, Expected: &cr}}, "device.app_reconciled", stored.OperationID, map[string]any{"receiptId": receiptID, "resolution": resolution})
	return stored, err
}

func (a *Authority) PlanAppRecovery(ctx context.Context, workspace, id string) (contracts.AppRecoveryPlan, error) {
	var op contracts.AppOperation
	revision, err := a.Store.GetInWorkspace(ctx, "app_operation", id, workspace, &op)
	if err != nil {
		return contracts.AppRecoveryPlan{}, err
	}
	plan := contracts.AppRecoveryPlan{OperationID: id, DeviceID: op.DeviceID, WorkspaceID: workspace, OperationRevision: revision, SourceID: op.SourceID, CreatedAt: store.Now(), Status: "unresolved"}
	if op.Resolution != "" && op.Resolution != "unresolved" {
		plan.Status = "already_closed"
	} else if a.AppSources == nil {
		plan.Reason = "APP_EXECUTION_SOURCE_UNAVAILABLE"
	} else if source, err := a.appSource(ctx, op); err != nil {
		plan.Reason = appErrorCode(err)
	} else if source.Native != nil {
		var input contracts.NativeInput
		_, inputErr := a.Store.GetInWorkspace(ctx, "input", source.Native.InputID, workspace, &input)
		switch {
		case errors.Is(inputErr, store.ErrNotFound):
			plan.Status = "reconcilable"
		case inputErr != nil:
			plan.Reason = appErrorCode(inputErr)
		case input.Settlement == "running":
			plan.Reason = "APP_NATIVE_INPUT_UNCONFIRMED"
		case input.Settlement == "interrupted" && !a.releaseResolved(ctx, input):
			plan.Reason = "APP_NATIVE_SESSION_RETIREMENT_REQUIRED"
		default:
			plan.Status = "reconcilable"
		}
	} else if snapshot, err := a.AppSources.Inspect(ctx, source.Binding); err != nil {
		plan.Reason = appErrorCode(err)
	} else {
		_, failureErr := a.originalAppFailure(ctx, op, source, snapshot)
		switch {
		case snapshot.Journal.Result != nil && snapshot.Journal.Result.Outcome != "unknown" && snapshot.Closed:
			plan.Status = "reconcilable"
		case failureErr == nil:
			plan.Status = "reconcilable"
		case snapshot.InstallationResolution != nil:
			plan.Status = "reconcilable"
		case snapshot.Journal.Installation != nil && snapshot.Closed && !snapshot.Alive:
			if _, ok := a.providers[source.Binding.Spec.Device.Platform].(providers.AppInstallationRecovery); ok {
				plan.Status = "retirable_transaction"
			} else {
				plan.Reason = "APP_INSTALLATION_RECOVERY_UNSUPPORTED"
			}
		case snapshot.Journal.Installation == nil && len(snapshot.Journal.Commands) == 0 && (snapshot.Gate == "prepared" || snapshot.Gate == "permitted" || snapshot.Gate == "closed"):
			plan.Status = "closable_before_dispatch"
		case source.Binding.Spec.Device.Platform == "android" && snapshot.Closed && !snapshot.Alive && snapshot.Journal.Transactions["android-package-installer"] != nil:
			if _, ok := a.providers[source.Binding.Spec.Device.Platform].(providers.AppTransactionManager); ok {
				plan.Status = "retirable_transaction"
			} else {
				plan.Reason = "APP_TRANSACTION_RETIREMENT_UNSUPPORTED"
			}
		default:
			plan.Reason = "APP_ORIGINAL_RESULT_OR_TRANSACTION_UNCONFIRMED"
		}
	}
	fingerprint := []any{workspace, id, revision, plan.SourceID, plan.Status, plan.Reason}
	if plan.Status == "retirable_transaction" {
		source, sourceErr := a.appSource(ctx, op)
		if sourceErr != nil {
			return plan, sourceErr
		}
		var history []string
		var status, reason string
		var historyErr error
		switch source.Binding.Spec.Device.Platform {
		case "android":
			history, status, reason, historyErr = a.androidAppRetirementHistory(ctx, op, source)
		case "harmony":
			history, status, reason, historyErr = a.harmonyInstallationRetirementHistory(ctx, op, source)
		}
		if historyErr != nil {
			return plan, historyErr
		}
		if status != "" {
			plan.Status, plan.Reason = status, reason
			fingerprint = []any{workspace, id, revision, plan.SourceID, plan.Status, plan.Reason}
		}
		if len(history) > 0 {
			fingerprint = append(fingerprint, history)
		}
	}
	raw, _ := json.Marshal(fingerprint)
	hash := sha256.Sum256(raw)
	plan.PlanID = "app_recovery_" + hex.EncodeToString(hash[:16])
	var prior contracts.AppRecoveryPlan
	if _, err = a.Store.GetInWorkspace(ctx, "app_recovery_plan", plan.PlanID, workspace, &prior); err == nil {
		return prior, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return plan, err
	}
	err = a.Store.Batch(ctx, []store.Doc{{Kind: "app_recovery_plan", ID: plan.PlanID, Workspace: workspace, Value: plan, CreateOnly: true}}, "device.app_recovery_planned", id, nil)
	if errors.Is(err, store.ErrConflict) {
		_, err = a.Store.GetInWorkspace(ctx, "app_recovery_plan", plan.PlanID, workspace, &plan)
	}
	return plan, err
}

func (a *Authority) ReconcileApp(ctx context.Context, workspace, id string) (contracts.AppOperation, error) {
	op, err := a.AppOperation(ctx, workspace, id)
	if err != nil {
		return op, err
	}
	if op.Resolution != "" && op.Resolution != "unresolved" {
		return op, nil
	}
	if a.AppSources == nil {
		return op, errors.New("APP_EXECUTION_SOURCE_UNAVAILABLE")
	}
	source, err := a.appSource(ctx, op)
	if err != nil {
		return op, err
	}
	if source.Native != nil {
		return a.reconcileNativeApp(ctx, op, source)
	}
	snapshot, err := a.AppSources.Inspect(ctx, source.Binding)
	if err != nil {
		return op, err
	}
	if snapshot.Journal.Result != nil && snapshot.Journal.Result.Outcome != "unknown" && snapshot.Closed {
		return a.importAppResult(ctx, op, source, snapshot)
	}
	if snapshot.InstallationResolution != nil {
		return a.applyAppResolution(ctx, op, source, snapshot.InstallationResolution.Result, false)
	}
	if _, failureErr := a.originalAppFailure(ctx, op, source, snapshot); failureErr == nil {
		return a.resolveAppFailure(ctx, op, source, snapshot)
	} else if snapshot.Resolution != nil {
		return op, failureErr
	}
	if snapshot.Retirement != nil && snapshot.Closed {
		return a.applyAppResolution(ctx, op, source, appsource.Result{Outcome: "retired_effects_unknown", Proof: snapshot.Retirement.Proof, At: snapshot.Retirement.At}, true)
	}
	// Inspecting a recovery action never dispatches it again. Its original
	// completion, or the exact platform transaction finality, can be imported.
	actions, err := a.Store.List(ctx, "app_recovery_action", workspace)
	if err != nil {
		return op, err
	}
	for _, raw := range actions {
		var action appRecoveryAction
		if err = json.Unmarshal(raw, &action); err != nil {
			return op, err
		}
		if action.Plan.OperationID != id {
			continue
		}
		if action.Source.Binding.Spec.SourceID == "" {
			continue
		}
		rs, inspectErr := a.AppSources.Inspect(ctx, action.Source.Binding)
		recoveryClosed := false
		if inspectErr == nil && rs.Closed && rs.Journal.Result != nil && rs.Journal.Result.Outcome != "unknown" {
			if err = a.closeAppRecoverySource(ctx, action, rs, ""); err != nil {
				return op, err
			}
			recoveryClosed = true
			if rs.Journal.Result.Outcome == "settled_ok" {
				if rs.Journal.Installation != nil {
					return a.finishAppInstallationRetirement(ctx, op, source, snapshot, *rs.Journal.Installation)
				}
				return a.finishAppRetirement(ctx, op, source, snapshot, rs.Journal.Result.Proof)
			}
		}
		if snapshot.Closed && !snapshot.Alive && inspectErr == nil && rs.Closed {
			p, ok := a.providers[source.Binding.Spec.Device.Platform].(providers.AppTransactionManager)
			if !ok {
				continue
			}
			proof, readErr := p.InspectAppTransaction(ctx, source.Binding.Spec.Device, source.Binding.Spec.Request, snapshot.Journal.Transactions["android-package-installer"])
			if readErr == nil {
				// A terminal recovery source is already closed by its own
				// result. In particular, a preflight rejection has no remote
				// transaction to retire. The new history proves finality of
				// the original installer, not a mutation by this source.
				if !recoveryClosed {
					if err = a.closeAppRecoverySource(ctx, action, rs, proof); err != nil {
						return op, err
					}
				}
				return a.finishAppRetirement(ctx, op, source, snapshot, proof)
			}
		}
	}
	return op, errors.New("APP_ORIGINAL_RESULT_UNCONFIRMED")
}

func (a *Authority) ExecuteAppRecovery(ctx context.Context, workspace, planID string) (contracts.AppOperation, error) {
	var plan contracts.AppRecoveryPlan
	if _, err := a.Store.GetInWorkspace(ctx, "app_recovery_plan", planID, workspace, &plan); err != nil {
		return contracts.AppOperation{}, err
	}
	op, err := a.AppOperation(ctx, workspace, plan.OperationID)
	if err != nil {
		return op, err
	}
	if op.Resolution != "" && op.Resolution != "unresolved" {
		return op, nil
	}
	var existing appRecoveryAction
	if _, err = a.Store.GetInWorkspace(ctx, "app_recovery_action", planID, workspace, &existing); err == nil {
		return a.ReconcileApp(ctx, workspace, op.OperationID)
	} else if !errors.Is(err, store.ErrNotFound) {
		return op, err
	}
	current, err := a.PlanAppRecovery(ctx, workspace, op.OperationID)
	if err != nil {
		return op, err
	}
	if current.PlanID != planID || current.OperationRevision != plan.OperationRevision || current.Status != plan.Status {
		return op, errors.New("APP_RECOVERY_PLAN_STALE")
	}
	if plan.Status == "reconcilable" {
		return a.ReconcileApp(ctx, workspace, op.OperationID)
	}
	source, err := a.appSource(ctx, op)
	if err != nil {
		return op, err
	}
	if err = a.validateAppRecoveryOwner(ctx, op, source); err != nil {
		return op, err
	}
	if plan.Status == "closable_before_dispatch" {
		closed, err := a.closeAppSource(ctx, source.Binding, nil)
		if err != nil {
			return op, err
		}
		if !closed.Closed || closed.Journal.Installation != nil || len(closed.Journal.Commands) != 0 || closed.Gate != "closed" {
			return op, errors.New("APP_DISPATCH_CLOSURE_UNCONFIRMED")
		}
		return a.applyAppResolution(ctx, op, source, appsource.Result{Outcome: "rejected_before_effect", Proof: "source-gate-closed-before-mutating-intent:" + op.SourceID, At: store.Now()}, false)
	}
	if plan.Status != "retirable_transaction" {
		return op, errors.New("APP_TRANSACTION_RETIREMENT_UNSUPPORTED")
	}
	snapshot, err := a.AppSources.Inspect(ctx, source.Binding)
	if err != nil {
		return op, err
	}
	if !snapshot.Closed || snapshot.Alive {
		return op, errors.New("APP_ORIGINAL_SOURCE_STILL_ACTIVE")
	}
	transaction := snapshot.Journal.Transactions["android-package-installer"]
	target := &appsource.RetirementTarget{SourceID: op.SourceID, Kind: "android-package-installer", Transaction: transaction}
	if snapshot.Journal.Installation != nil {
		if !appInstallationCommandsClosed(snapshot) {
			snapshot, err = a.retireAppInstallationWaiters(ctx, op, source, snapshot)
			if err != nil {
				return op, err
			}
		}
		target = &appsource.RetirementTarget{SourceID: op.SourceID, Kind: "harmony-install-source", Installation: snapshot.Journal.Installation}
	} else if source.Binding.Spec.Device.Platform != "android" || transaction == nil {
		return op, errors.New("APP_INSTALL_TRANSACTION_NOT_RECORDED")
	}
	recoverySpec := source.Binding.Spec
	recoverySpec.SourceID = store.ID("app_source")
	recoverySpec.OperationID = planID
	recoverySpec.Deadline = time.Now().Add(a.lifecycleSettle).UTC().Format(time.RFC3339Nano)
	recoverySpec.Retire = target
	action := appRecoveryAction{Plan: plan, Source: appSourceRecord{Binding: appsource.Binding{Spec: recoverySpec}}, State: "preparing"}
	if err = a.Store.Batch(ctx, []store.Doc{{Kind: "app_recovery_action", ID: planID, Workspace: workspace, Value: action, CreateOnly: true}}, "device.app_retirement_preparing", op.OperationID, nil); err != nil {
		return op, err
	}
	done := make(chan struct{})
	go func() { defer close(done); a.executeAppRetirement(op, source, snapshot, action) }()
	select {
	case <-ctx.Done():
		return op, ctx.Err()
	case <-done:
		return a.ReconcileApp(context.WithoutCancel(ctx), workspace, op.OperationID)
	}
}

func (a *Authority) validateAppRecoveryOwner(ctx context.Context, op contracts.AppOperation, source appSourceRecord) error {
	var d contracts.Device
	if _, err := a.Store.Get(ctx, "device", op.DeviceID, &d); err != nil {
		return err
	}
	var h contracts.Hold
	if _, err := a.Store.GetInWorkspace(ctx, "hold", op.HoldID, op.WorkspaceID, &h); err != nil {
		return err
	}
	if h.OwnerID != op.OperationID || h.OwnerKind != "management" || h.State == "released" || d.HoldID != op.HoldID || !sameRecoveryGeneration(source.Binding.Spec.Device, d) {
		return errors.New("APP_OPERATION_OWNER_OR_GENERATION_CHANGED")
	}
	return nil
}

func (a *Authority) executeAppRetirement(op contracts.AppOperation, source appSourceRecord, snapshot appsource.Snapshot, action appRecoveryAction) {
	deadline, err := time.Parse(time.RFC3339Nano, action.Source.Binding.Spec.Deadline)
	if err != nil {
		return
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	action.Source.Binding, err = a.AppSources.Prepare(ctx, action.Source.Binding.Spec)
	if err != nil {
		if closed, closeErr := a.closeAppSource(ctx, action.Source.Binding, nil); closeErr == nil && closed.Closed {
			_ = a.closeAppRecoverySource(ctx, action, closed, "")
		}
		return
	}
	lock := a.lane(op.DeviceID)
	lock.Lock()
	err = a.validateAppRecoveryOwner(ctx, op, source)
	var revision int64
	if err == nil {
		revision, err = a.Store.GetInWorkspace(ctx, "app_recovery_action", action.Plan.PlanID, op.WorkspaceID, &appRecoveryAction{})
	}
	if err == nil {
		action.State = "dispatching"
		err = a.Store.Batch(ctx, []store.Doc{{Kind: "app_recovery_action", ID: action.Plan.PlanID, Workspace: op.WorkspaceID, Value: action, Expected: &revision}}, "device.app_retirement_dispatching", op.OperationID, nil)
	}
	lock.Unlock()
	if err != nil {
		if closed, closeErr := a.closeAppSource(ctx, action.Source.Binding, nil); closeErr == nil && closed.Closed {
			_ = a.closeAppRecoverySource(ctx, action, closed, "")
		}
		return
	}
	if err = a.AppSources.Dispatch(ctx, action.Source.Binding); err != nil {
		return
	}
	for {
		s, err := a.AppSources.Inspect(ctx, action.Source.Binding)
		if err != nil {
			return
		}
		if s.Closed && s.Journal.Result != nil {
			if s.Journal.Result.Outcome == "settled_ok" {
				if closeErr := a.closeAppRecoverySource(ctx, action, s, ""); closeErr == nil {
					if s.Journal.Installation != nil {
						_, _ = a.finishAppInstallationRetirement(ctx, op, source, snapshot, *s.Journal.Installation)
					} else {
						_, _ = a.finishAppRetirement(ctx, op, source, snapshot, s.Journal.Result.Proof)
					}
				}
			} else if s.Journal.Result.Outcome == "unknown" {
				_ = a.recordAppRecoveryState(ctx, action, s.Journal.Binding, "unknown")
			} else {
				_ = a.closeAppRecoverySource(ctx, action, s, "")
			}
			return
		}
		if s.Closed {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// The retirement operation has its own real process and child closure. A
// terminal source result is not imported while that source still owns children;
// an uncertain source may close only against the same exact remote finality.
func (a *Authority) closeAppRecoverySource(ctx context.Context, action appRecoveryAction, snapshot appsource.Snapshot, proof string) error {
	if !snapshot.Closed || snapshot.Alive || !reflect.DeepEqual(snapshot.Journal.Binding.Spec, action.Source.Binding.Spec) {
		return errors.New("APP_RETIREMENT_SOURCE_CLOSURE_UNCONFIRMED")
	}
	var retirement *appsource.Retirement
	state := "not_dispatched"
	if proof != "" {
		target := action.Source.Binding.Spec.Retire
		if target == nil {
			return errors.New("APP_RETIREMENT_SOURCE_BINDING_INVALID")
		}
		retirement = &appsource.Retirement{SourceID: action.Source.Binding.Spec.SourceID, Kind: target.Kind, Transaction: target.Transaction, Proof: proof}
		state = "retired_effects_unknown"
	} else if snapshot.Journal.Result != nil {
		state = snapshot.Journal.Result.Outcome
		if state == "unknown" {
			return errors.New("APP_RETIREMENT_SOURCE_EFFECTS_UNCONFIRMED")
		}
	} else if snapshot.Gate != "closed" || len(snapshot.Journal.Commands) != 0 {
		return errors.New("APP_RETIREMENT_SOURCE_RESULT_UNCONFIRMED")
	}
	closed, err := a.closeAppSource(ctx, action.Source.Binding, retirement)
	if err != nil || !closed.Closed {
		return errors.Join(errors.New("APP_RETIREMENT_SOURCE_CLOSURE_UNCONFIRMED"), err)
	}
	return a.recordAppRecoveryState(ctx, action, closed.Journal.Binding, state)
}

func (a *Authority) recordAppRecoveryState(ctx context.Context, action appRecoveryAction, binding appsource.Binding, state string) error {
	if !reflect.DeepEqual(binding.Spec, action.Source.Binding.Spec) {
		return errors.New("APP_RETIREMENT_SOURCE_CHANGED")
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var stored appRecoveryAction
	revision, err := a.Store.GetInWorkspace(persist, "app_recovery_action", action.Plan.PlanID, action.Plan.WorkspaceID, &stored)
	if err != nil {
		return err
	}
	if stored.Source.Binding.Spec.SourceID != action.Source.Binding.Spec.SourceID || !reflect.DeepEqual(stored.Source.Binding.Spec, action.Source.Binding.Spec) {
		return errors.New("APP_RETIREMENT_SOURCE_CHANGED")
	}
	if stored.State == state {
		return nil
	}
	stored.Source.Binding, stored.State = binding, state
	return a.Store.Batch(persist, []store.Doc{{Kind: "app_recovery_action", ID: action.Plan.PlanID, Workspace: action.Plan.WorkspaceID, Value: stored, Expected: &revision}}, "device.app_retirement_source_closed", action.Plan.OperationID, map[string]any{"state": state})
}

func (a *Authority) finishAppRetirement(ctx context.Context, op contracts.AppOperation, source appSourceRecord, snapshot appsource.Snapshot, proof string) (contracts.AppOperation, error) {
	if err := a.validateAppRecoveryOwner(ctx, op, source); err != nil {
		return op, err
	}
	retirement := &appsource.Retirement{SourceID: op.SourceID, Kind: "android-package-installer", Transaction: snapshot.Journal.Transactions["android-package-installer"], Proof: proof}
	closed, err := a.closeAppSource(ctx, source.Binding, retirement)
	if err != nil {
		return op, err
	}
	if !closed.Closed || closed.Retirement == nil {
		return op, errors.New("APP_SOURCE_RETIREMENT_UNCONFIRMED")
	}
	return a.applyAppResolution(ctx, op, source, appsource.Result{Outcome: "retired_effects_unknown", Proof: closed.Retirement.Proof, At: closed.Retirement.At}, true)
}

func (a *Authority) recoverAppOperations(ctx context.Context) error {
	rows, err := a.Store.List(ctx, "app_operation", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var op contracts.AppOperation
		if err = json.Unmarshal(raw, &op); err != nil {
			return err
		}
		if op.State != "preparing" && op.State != "dispatching" && op.State != "unknown" {
			continue
		}
		if op.Resolution != "" && op.Resolution != "unresolved" {
			continue
		}
		if op.SourceID == "" || a.AppSources == nil {
			if op.State != "unknown" {
				_, err = a.settleAppOperation(op, "", errors.New("APP_ORIGINAL_SOURCE_NOT_RECORDED"))
			}
			if err != nil {
				return err
			}
			continue
		}
		source, sourceErr := a.appSource(ctx, op)
		if sourceErr != nil {
			if op.State != "unknown" {
				_, err = a.settleAppOperation(op, "", sourceErr)
			}
			if err != nil {
				return err
			}
			continue
		}
		if source.Native != nil {
			if _, reconcileErr := a.reconcileNativeApp(ctx, op, source); reconcileErr != nil {
				if _, err = a.settleAppOperation(op, "", reconcileErr); err != nil {
					return err
				}
			}
			continue
		}
		if op.State == "preparing" {
			if _, err = a.closeAppSource(ctx, source.Binding, nil); err == nil || errors.Is(err, os.ErrNotExist) {
				if source.Artifact != "" {
					if err = removeAppArtifact(source); err != nil {
						_, settleErr := a.settleAppOperation(op, "", err)
						if settleErr != nil {
							return settleErr
						}
						continue
					}
				}
				_, err = a.settleAppOperation(op, "", providers.RejectApp(errors.New("ENGINE_RESTARTED_BEFORE_APP_DISPATCH")))
				if err != nil {
					return err
				}
				continue
			}
		}
		if _, reconcileErr := a.ReconcileApp(ctx, op.WorkspaceID, op.OperationID); reconcileErr == nil {
			continue
		}
		if op.State != "unknown" {
			if _, err = a.settleAppOperation(op, "", errors.New("ENGINE_RESTARTED_DURING_APP_OPERATION")); err != nil {
				return err
			}
		}
		deadline, parseErr := time.Parse(time.RFC3339Nano, op.Deadline)
		if parseErr == nil && time.Now().Before(deadline) {
			go func(op contracts.AppOperation, source appSourceRecord) {
				wait, cancel := context.WithDeadline(context.Background(), deadline)
				defer cancel()
				a.awaitAppSource(wait, op, source)
			}(op, source)
		}
	}
	return nil
}

// The original installation is resolved only from the separately admitted
// retirement source's durable checkpoint, never a mutating Authority HDC call.
func (a *Authority) finishAppInstallationRetirement(ctx context.Context, op contracts.AppOperation, source appSourceRecord, snapshot appsource.Snapshot, inspection providers.AppInstallationCheckpoint) (contracts.AppOperation, error) {
	if err := a.validateAppRecoveryOwner(ctx, op, source); err != nil {
		return op, err
	}
	if !snapshot.Closed || snapshot.Alive || snapshot.Journal.Installation == nil || !reflect.DeepEqual(snapshot.Journal.Binding, source.Binding) {
		return op, errors.New("APP_INSTALLATION_SOURCE_NOT_CLOSED")
	}
	resolver, ok := a.AppSources.(interface {
		ResolveInstallation(context.Context, appsource.Binding, providers.AppInstallationCheckpoint, providers.AppInstallationCheckpoint) (appsource.Snapshot, error)
	})
	if !ok {
		return op, errors.New("APP_INSTALLATION_RESOLUTION_UNSUPPORTED")
	}
	closed, err := resolver.ResolveInstallation(ctx, source.Binding, *snapshot.Journal.Installation, inspection)
	if err != nil {
		return op, err
	}
	if !closed.Closed || closed.Alive || closed.InstallationResolution == nil {
		return op, errors.New("APP_INSTALLATION_RESOLUTION_UNCONFIRMED")
	}
	return a.applyAppResolution(ctx, op, source, closed.InstallationResolution.Result, false)
}

func removeAppArtifact(source appSourceRecord) error {
	path := source.Artifact
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if source.ArtifactState != "ready" || source.ArtifactHash == "" || source.ArtifactSize <= 0 {
		return errors.New("APP_ARTIFACT_OWNERSHIP_UNCONFIRMED")
	}
	if !info.Mode().IsRegular() || info.Size() != source.ArtifactSize {
		return errors.New("APP_ARTIFACT_CLOSURE_IDENTITY_CHANGED")
	}
	input, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	opened, err := input.Stat()
	if err != nil || !os.SameFile(info, opened) {
		input.Close()
		return errors.New("APP_ARTIFACT_CLOSURE_IDENTITY_CHANGED")
	}
	hash := sha256.New()
	_, readErr := io.Copy(hash, input)
	closeErr := input.Close()
	if readErr != nil {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	if hex.EncodeToString(hash.Sum(nil)) != source.ArtifactHash {
		return errors.New("APP_ARTIFACT_CLOSURE_IDENTITY_CHANGED")
	}
	if err = os.Remove(path); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func appInstallationCommandsClosed(snapshot appsource.Snapshot) bool {
	if snapshot.InstallationProducersClosed {
		return true
	}
	for _, c := range snapshot.Journal.Commands {
		if c.FinishedAt == "" || !c.ChildrenClosed {
			return false
		}
	}
	return true
}

func (a *Authority) retireAppInstallationWaiters(ctx context.Context, op contracts.AppOperation, source appSourceRecord, snapshot appsource.Snapshot) (appsource.Snapshot, error) {
	manager, ok := a.providers[source.Binding.Spec.Device.Platform].(providers.AppInstallationRecovery)
	if !ok {
		return snapshot, errors.New("APP_INSTALLATION_RECOVERY_UNSUPPORTED")
	}
	owner, ok := a.AppSources.(interface {
		CheckpointInstallationTerminal(context.Context, appsource.Binding, providers.AppInstallationCheckpoint, providers.AppInstallationCheckpoint) (appsource.Snapshot, error)
		RetireInstallationChildren(context.Context, appsource.Binding) (appsource.Snapshot, error)
	})
	if !ok {
		return snapshot, errors.New("APP_INSTALLATION_PRODUCER_RETIREMENT_UNSUPPORTED")
	}
	if snapshot.Journal.Installation == nil {
		return snapshot, errors.New("APP_INSTALLATION_SOURCE_NOT_RECORDED")
	}
	if snapshot.InstallationTerminal == nil {
		inspection, err := manager.InspectAppInstallation(ctx, source.Binding.Spec.Device, source.Binding.Spec.Request, *snapshot.Journal.Installation)
		if err != nil {
			return snapshot, err
		}
		snapshot, err = owner.CheckpointInstallationTerminal(ctx, source.Binding, *snapshot.Journal.Installation, inspection)
		if err != nil {
			return snapshot, err
		}
	}
	lock := a.lane(op.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	if err := a.validateAppRecoveryOwner(ctx, op, source); err != nil {
		return snapshot, err
	}
	return owner.RetireInstallationChildren(ctx, source.Binding)
}

// Only a closed Android retirement rejected before any mutating command may
// admit a new explicit plan. The previous plan stays immutable and idempotent;
// an uncertain or already dispatched retirement still requires reconciliation.
func (a *Authority) androidAppRetirementHistory(ctx context.Context, op contracts.AppOperation, source appSourceRecord) ([]string, string, string, error) {
	rows, err := a.Store.List(ctx, "app_recovery_action", op.WorkspaceID)
	if err != nil {
		return nil, "", "", err
	}
	original, err := a.AppSources.Inspect(ctx, source.Binding)
	if err != nil {
		return nil, "", "", err
	}
	expected := original.Journal.Transactions["android-package-installer"]
	if expected == nil {
		return nil, "", "", errors.New("APP_INSTALL_TRANSACTION_NOT_RECORDED")
	}
	history := []string{}
	for _, raw := range rows {
		var action appRecoveryAction
		if err = json.Unmarshal(raw, &action); err != nil {
			return nil, "", "", err
		}
		if action.Plan.OperationID != op.OperationID {
			continue
		}
		target := action.Source.Binding.Spec.Retire
		if target == nil || target.Kind != "android-package-installer" || target.SourceID != op.SourceID || !reflect.DeepEqual(target.Transaction, expected) {
			return history, "unresolved", "APP_RETIREMENT_SOURCE_BINDING_INVALID", nil
		}
		snapshot, readErr := a.AppSources.Inspect(ctx, action.Source.Binding)
		if readErr != nil || !snapshot.Closed || snapshot.Alive || !appInstallationCommandsClosed(snapshot) {
			return history, "unresolved", "APP_RETIREMENT_SOURCE_CLOSURE_UNCONFIRMED", nil
		}
		if snapshot.Journal.Result != nil && snapshot.Journal.Result.Outcome == "settled_ok" {
			return history, "reconcilable", "", nil
		}
		if len(snapshot.Journal.Commands) != 0 || snapshot.Journal.Result == nil || snapshot.Journal.Result.Outcome != "rejected_before_effect" {
			return history, "unresolved", "APP_RETIREMENT_SOURCE_EFFECTS_UNCONFIRMED", nil
		}
		history = append(history, action.Plan.PlanID+":"+action.Source.Binding.Spec.SourceID)
	}
	sort.Strings(history)
	return history, "", "", nil
}

// A new explicit Harmony cleanup plan may follow a closed failed cleanup
// source. It never prepares or dispatches another installer and cannot race an
// older retirement producer.
func (a *Authority) harmonyInstallationRetirementHistory(ctx context.Context, op contracts.AppOperation, source appSourceRecord) ([]string, string, string, error) {
	rows, err := a.Store.List(ctx, "app_recovery_action", op.WorkspaceID)
	if err != nil {
		return nil, "", "", err
	}
	original, err := a.AppSources.Inspect(ctx, source.Binding)
	if err != nil {
		return nil, "", "", err
	}
	if original.Journal.Installation == nil {
		return nil, "", "", errors.New("APP_INSTALLATION_SOURCE_NOT_RECORDED")
	}
	expected := original.Journal.Installation
	history := []string{}
	for _, raw := range rows {
		var action appRecoveryAction
		if err = json.Unmarshal(raw, &action); err != nil {
			return nil, "", "", err
		}
		if action.Plan.OperationID != op.OperationID {
			continue
		}
		target := action.Source.Binding.Spec.Retire
		if target == nil || target.Kind != "harmony-install-source" || target.SourceID != op.SourceID || target.Installation == nil || target.Installation.SourceID != expected.SourceID || !bytes.Equal(target.Installation.Binding, expected.Binding) {
			return history, "unresolved", "APP_INSTALLATION_RETIREMENT_TASK_CHANGED", nil
		}
		snapshot, readErr := a.AppSources.Inspect(ctx, action.Source.Binding)
		if readErr != nil || !snapshot.Closed || snapshot.Alive || !appInstallationCommandsClosed(snapshot) {
			return history, "unresolved", "APP_INSTALLATION_RETIREMENT_PRODUCER_UNCONFIRMED", nil
		}
		// A stopped retirement attempt which issued no mutating command cannot
		// obstruct a fresh, explicitly admitted retirement. The original remote
		// installation remains pinned and must still supply its own closure.
		if len(snapshot.Journal.Commands) == 0 && snapshot.Journal.Result != nil && snapshot.Journal.Result.Outcome == "unknown" {
			history = append(history, action.Plan.PlanID+":"+action.Source.Binding.Spec.SourceID+":no-retirement-command")
			continue
		}
		cp := snapshot.Journal.Installation
		if cp == nil || cp.SourceID != expected.SourceID || cp.OperationID != expected.OperationID || cp.RequestHash != expected.RequestHash || cp.Deadline != expected.Deadline || !bytes.Equal(cp.Binding, expected.Binding) {
			return history, "unresolved", "APP_INSTALLATION_RETIREMENT_TERMINAL_UNCONFIRMED", nil
		}
		if !cp.HasTerminalEvidence() {
			// A retirement can close the remote gate but lose its result before
			// checkpointing. Read that exact source before admitting a fresh
			// cleanup owner; neither replay nor rewrite the previous attempt.
			manager := a.providers[source.Binding.Spec.Device.Platform].(providers.AppInstallationRecovery)
			inspection, inspectErr := manager.InspectAppInstallation(ctx, source.Binding.Spec.Device, source.Binding.Spec.Request, *expected)
			if inspectErr != nil || !inspection.HasTerminalEvidence() || inspection.SourceID != expected.SourceID || inspection.OperationID != expected.OperationID || inspection.RequestHash != expected.RequestHash || inspection.Deadline != expected.Deadline || !bytes.Equal(inspection.Binding, expected.Binding) {
				return history, "unresolved", "APP_INSTALLATION_RETIREMENT_TERMINAL_UNCONFIRMED", nil
			}
			history = append(history, action.Plan.PlanID+":"+action.Source.Binding.Spec.SourceID+":observed:"+inspection.Proof)
			continue
		}
		if cp.MaterialClosed && snapshot.Journal.Result != nil && snapshot.Journal.Result.Outcome == "settled_ok" {
			return history, "reconcilable", "", nil
		}
		history = append(history, action.Plan.PlanID+":"+action.Source.Binding.Spec.SourceID+":"+cp.Proof)
	}
	sort.Strings(history)
	return history, "", "", nil
}
