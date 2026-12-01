package authority

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/errs"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"time"

	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// Installing a package includes bulk transfer and platform installation. It is
// not a UI lifecycle action: an observed 399 MB USB transfer alone took 349s.
// Admit one finite deadline for the complete job, including artifact preparation.
const appInstallTimeout = 15 * time.Minute

type AppSourceManager interface {
	Prepare(context.Context, appsource.Spec) (appsource.Binding, error)
	Dispatch(context.Context, appsource.Binding) error
	Inspect(context.Context, appsource.Binding) (appsource.Snapshot, error)
	Close(context.Context, appsource.Binding, *appsource.Retirement) (appsource.Snapshot, error)
	ResolveFailure(context.Context, appsource.Binding, appsource.CommandResult, appsource.Result) (appsource.Snapshot, error)
	CloseForManualRelease(context.Context, appsource.Binding) (appsource.Snapshot, error)
}

// Closure has its own bounded settlement budget, independent of a detached RPC
// and of the already consumed mutation deadline. Close never renews dispatch.
func (a *Authority) closeAppSource(ctx context.Context, b appsource.Binding, retirement *appsource.Retirement) (appsource.Snapshot, error) {
	closure, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return a.AppSources.Close(closure, b, retirement)
}

type appSourceRecord struct {
	Native        *appNativeSource  `json:"native,omitempty"`
	Binding       appsource.Binding `json:"binding"`
	Artifact      string            `json:"artifact,omitempty"`
	ArtifactState string            `json:"artifactState,omitempty"`
	ArtifactSize  int64             `json:"artifactSize,omitempty"`
	ArtifactHash  string            `json:"artifactHash,omitempty"`
}

type appExecutionReceipt struct {
	ReceiptID   string `json:"receiptId"`
	OperationID string `json:"operationId"`
	SourceID    string `json:"sourceId"`
	WorkspaceID string `json:"workspaceId"`
	PrincipalID string `json:"principalId"`
	DeviceID    string `json:"deviceId"`
	HoldID      string `json:"holdId"`
	Outcome     string `json:"outcome"`
	Proof       string `json:"proof"`
	At          string `json:"at"`
	ErrorCode   string `json:"errorCode,omitempty"`
}

func (a *Authority) AppInventory(ctx context.Context, device string) (contracts.AppInventory, error) {
	d, err := a.Device(ctx, device)
	if err != nil {
		return contracts.AppInventory{}, err
	}
	p, ok := a.providers[d.Platform].(providers.AppManager)
	if !ok {
		return contracts.AppInventory{}, errors.New("APP_MANAGEMENT_UNSUPPORTED")
	}
	return p.Apps(ctx, d)
}

// InspectApp is a platform metadata read, independent of UI execution and App
// management ownership. It cannot launch or authorize a native action.
func (a *Authority) InspectApp(ctx context.Context, device, appID string) (contracts.AppInspection, error) {
	if !providers.ValidAppID(appID) {
		return contracts.AppInspection{}, errors.New("APP_ID_INVALID")
	}
	d, err := a.Device(ctx, device)
	if err != nil {
		return contracts.AppInspection{}, err
	}
	p, ok := a.providers[d.Platform].(providers.AppInspector)
	if !ok {
		return contracts.AppInspection{}, errors.New("APP_INSPECTION_UNSUPPORTED")
	}
	return p.InspectApp(ctx, d, appID)
}
func (a *Authority) AppOperation(ctx context.Context, workspace, id string) (contracts.AppOperation, error) {
	var op contracts.AppOperation
	_, err := a.Store.GetInWorkspace(ctx, "app_operation", id, workspace, &op)
	return op, err
}

// ManageApp owns admission, while the single-operation source owns only the
// admitted tool execution. RPC cancellation detaches this wait; it never kills
// or replays the operation. The immutable absolute deadline is not renewed.
func (a *Authority) ManageApp(ctx context.Context, workspace, principal, id, device string, request providers.AppRequest) (contracts.AppOperation, error) {
	var zero contracts.AppOperation
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return zero, errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	if id == "" || device == "" || principal == "" {
		return zero, errors.New("APP_OPERATION_IDENTITY_REQUIRED")
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return zero, err
	}
	sum := sha256.Sum256(raw)
	requestHash := hex.EncodeToString(sum[:])
	lock := a.lane(device)
	lock.Lock()
	d, err := a.Device(ctx, device)
	if err != nil {
		lock.Unlock()
		return zero, err
	}
	prior, err := a.AppOperation(ctx, workspace, id)
	if err == nil {
		lock.Unlock()
		if prior.DeviceID != device || prior.PrincipalID != principal || prior.Action != request.Action || prior.RequestHash != requestHash {
			return zero, errors.New("APP_OPERATION_ID_CONFLICT")
		}
		return prior, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		lock.Unlock()
		return zero, err
	}
	if a.AppSources == nil {
		lock.Unlock()
		return zero, errors.New("APP_EXECUTION_SOURCE_UNAVAILABLE")
	}
	if d.HoldID != "" || d.ActiveInputID != "" || d.Fenced {
		lock.Unlock()
		return zero, errors.New("DEVICE_BUSY")
	}
	if d.PreparationID != "" {
		var prep contracts.PreparationRecord
		if _, err = a.Store.Get(ctx, "preparation", d.PreparationID, &prep); err != nil {
			lock.Unlock()
			return zero, err
		}
		if prep.State != "completed" && prep.State != "resources_closed" {
			lock.Unlock()
			return zero, errors.New("DEVICE_BUSY")
		}
	}
	p, ok := a.providers[d.Platform].(providers.AppManager)
	if !ok {
		lock.Unlock()
		return zero, errors.New("APP_MANAGEMENT_UNSUPPORTED")
	}
	// XCTest's Runner needs the test host environment supplied by device.prepare,
	// including when no execution connection is currently published.
	if d.Platform == "ios" && request.AppID == "dev.vilox.automation.xctrunner" &&
		(request.Action == "launch" || request.Action == "open-url") {
		lock.Unlock()
		return zero, errors.New("EXECUTOR_REQUIRES_PREPARATION_LIFECYCLE")
	}
	native, err := a.selectNativeAppSource(ctx, workspace, d, request)
	if err != nil {
		lock.Unlock()
		return zero, err
	}
	lifetime := a.lifecycleSettle
	if request.Action == "install" {
		lifetime = appInstallTimeout
	}
	op := contracts.AppOperation{OperationID: id, DeviceID: device, WorkspaceID: workspace, PrincipalID: principal, Action: request.Action, AppID: request.AppID, RequestHash: requestHash, State: "preparing", HoldID: store.ID("hold"), SourceID: store.ID("app_source"), EngineInstance: a.studioInstance, CreatedAt: store.Now(), UpdatedAt: store.Now(), Deadline: time.Now().Add(lifetime).UTC().Format(time.RFC3339Nano)}
	h := contracts.Hold{HoldID: op.HoldID, DeviceID: device, WorkspaceID: workspace, OwnerID: id, OwnerKind: "management", Epoch: d.Epoch, State: "active", RenewedAt: store.Now()}
	spec := appsource.Spec{SourceID: op.SourceID, OperationID: id, WorkspaceID: workspace, PrincipalID: principal, HoldID: op.HoldID, RequestHash: requestHash, Deadline: op.Deadline, Device: d, Request: request}
	source := appSourceRecord{Binding: appsource.Binding{Spec: spec}, Native: native}
	if native != nil {
		native.InputID = "app_native_" + op.SourceID
	}
	if request.Action == "install" {
		source.Artifact, err = a.appArtifactPath(op.SourceID, d.Platform)
		if err != nil {
			lock.Unlock()
			return zero, err
		}
		source.ArtifactState = "creating"
	}
	d.HoldID = h.HoldID
	source.Binding.Spec.Device = d
	closure := contracts.ResourceClosure{ResourceID: id, Kind: "app_operation", OwnerScope: "management", OwnerID: id, DeviceID: device, Critical: true, Status: "pending"}
	err = a.Store.Batch(ctx, []store.Doc{{Kind: "app_operation", ID: id, Workspace: workspace, Value: op, CreateOnly: true}, {Kind: "app_source", ID: op.SourceID, Workspace: workspace, Value: source, CreateOnly: true}, {Kind: "hold", ID: h.HoldID, Workspace: workspace, Value: h, CreateOnly: true}, {Kind: "device", ID: device, Value: d}, {Kind: "closure", ID: id, Workspace: workspace, Value: closure, CreateOnly: true}}, "device.app_preparing", id, nil)
	lock.Unlock()
	if err != nil {
		return zero, err
	}
	done := make(chan error, 1)
	go func() { done <- a.executeAppOperation(op, source, p) }()
	select {
	case <-ctx.Done():
		return op, ctx.Err()
	case executionErr := <-done:
		stored, readErr := a.AppOperation(context.WithoutCancel(ctx), workspace, id)
		if readErr != nil {
			// Execution was admitted. Preserve its original locator even when
			// the final read fails; an empty result would look like rejection.
			return op, errors.Join(executionErr, readErr)
		}
		return stored, errors.Join(executionErr, readErr)
	}
}

func (a *Authority) executeAppOperation(op contracts.AppOperation, source appSourceRecord, p providers.AppManager) error {
	deadline, err := time.Parse(time.RFC3339Nano, op.Deadline)
	if err != nil {
		_, settleErr := a.settleAppOperation(op, "", providers.RejectApp(err))
		return settleErr
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	cleanup := func() error { return nil }
	canCleanup := true
	defer func() {
		if canCleanup {
			cleanup()
		}
	}()
	rejectAfterCleanup := func(cause error) error {
		if !canCleanup {
			return cause
		}
		if cleanupErr := cleanup(); cleanupErr != nil {
			canCleanup = false
			return errors.Join(cause, cleanupErr)
		}
		canCleanup = false
		return providers.RejectApp(cause)
	}
	request := source.Binding.Spec.Request
	if request.Action == "install" {
		request.Artifact, op.ArtifactHash, source.ArtifactSize, cleanup, err = a.freezeAppArtifact(ctx, op.WorkspaceID, source.Binding.Spec.Device.Platform, request.Artifact, source.Artifact)
		if err != nil {
			_, settleErr := a.settleAppOperation(op, "", rejectAfterCleanup(err))
			return settleErr
		}
		// Cleanup remains with this admission until the source takes ownership.
		// Unknown sources retain the persisted snapshot for formal recovery.
		source.Artifact, source.ArtifactState, source.ArtifactHash = request.Artifact, "ready", op.ArtifactHash
		// Publish ownership of the frozen bytes before package identity or
		// platform preparation. If a provider blocks or the host exits here,
		// startup recovery can distinguish an owned artifact from an unfinished
		// copy and close the source without guessing whether a remote install ran.
		var artifactRevision int64
		artifactRevision, err = a.Store.GetInWorkspace(ctx, "app_source", op.SourceID, op.WorkspaceID, &appSourceRecord{})
		if err == nil {
			err = a.Store.Batch(ctx, []store.Doc{{Kind: "app_source", ID: op.SourceID, Workspace: op.WorkspaceID, Value: source, Expected: &artifactRevision}}, "device.app_artifact_frozen", op.OperationID, nil)
		}
		if err != nil {
			_, settleErr := a.settleAppOperation(op, "", rejectAfterCleanup(err))
			return settleErr
		}
		request.AppID, err = p.AppArtifactIdentity(ctx, source.Binding.Spec.Device, request.Artifact)
		if err != nil {
			_, settleErr := a.settleAppOperation(op, "", rejectAfterCleanup(err))
			return settleErr
		}
	}
	if err = providers.ValidateAppRequest(request); err != nil {
		_, settleErr := a.settleAppOperation(op, "", rejectAfterCleanup(err))
		return settleErr
	}
	op.AppID = request.AppID
	// Idle executor packages allow installation, removal and process closure.
	// A published preparation/binding requires the dedicated lifecycle. For
	// installs the identity comes from the frozen artifact, not the caller.
	// Opening the Agent settings does not replace its test executor. On
	// Harmony, only the ordinary EntryAbility is a settings entry: the same
	// package also declares the Runner and the capture control ability.
	platform := source.Binding.Spec.Device.Platform
	agentForeground := request.AppID == "dev.vilox.mobile" && request.Action == "launch" &&
		(platform == "android" || platform == "harmony" && request.Module == "entry" && request.Ability == "EntryAbility")
	if (request.AppID == "dev.vilox.mobile" || request.AppID == "dev.vilox.automation.xctrunner") &&
		(source.Binding.Spec.Device.PreparationID != "" || source.Binding.Spec.Device.SessionID != "" || source.Binding.Spec.Device.ConnectionGeneration != "") && !agentForeground {
		_, settleErr := a.settleAppOperation(op, "", rejectAfterCleanup(errors.New("EXECUTOR_REQUIRES_PREPARATION_LIFECYCLE")))
		return settleErr
	}
	if source.Native != nil {
		return a.executeNativeAppOperation(ctx, op, source)
	}
	source.Binding.Spec.Request = request
	var sourceRevision int64
	sourceRevision, err = a.Store.GetInWorkspace(ctx, "app_source", op.SourceID, op.WorkspaceID, &appSourceRecord{})
	if err == nil {
		err = a.Store.Batch(ctx, []store.Doc{{Kind: "app_source", ID: op.SourceID, Workspace: op.WorkspaceID, Value: source, Expected: &sourceRevision}}, "device.app_source_reserved", op.OperationID, nil)
	}
	if err != nil {
		_, settleErr := a.settleAppOperation(op, "", rejectAfterCleanup(err))
		return settleErr
	}
	canCleanup = false
	source.Binding, err = a.AppSources.Prepare(ctx, source.Binding.Spec)
	if err != nil {
		if _, closeErr := a.closeAppSource(context.Background(), source.Binding, nil); closeErr == nil {
			canCleanup = true
			_, settleErr := a.settleAppOperation(op, "", rejectAfterCleanup(err))
			return settleErr
		} else {
			_, settleErr := a.settleAppOperation(op, "", err)
			return settleErr
		}
	}
	lock := a.lane(op.DeviceID)
	lock.Lock()
	var current contracts.Device
	_, err = a.Store.Get(ctx, "device", op.DeviceID, &current)
	if err == nil && (current.HoldID != op.HoldID || !sameRecoveryGeneration(source.Binding.Spec.Device, current)) {
		err = errors.New("APP_OPERATION_OWNER_CHANGED")
	}
	var stored contracts.AppOperation
	var revision int64
	if err == nil {
		revision, err = a.Store.GetInWorkspace(ctx, "app_operation", op.OperationID, op.WorkspaceID, &stored)
	}
	if err == nil && (stored.State != "preparing" || stored.RequestHash != op.RequestHash || stored.SourceID != op.SourceID) {
		err = errors.New("APP_OPERATION_STATE_CHANGED")
	}
	if err == nil {
		sourceRevision, err = a.Store.GetInWorkspace(ctx, "app_source", op.SourceID, op.WorkspaceID, &appSourceRecord{})
	}
	if err == nil {
		op.State, op.UpdatedAt = "dispatching", store.Now()
		err = a.Store.Batch(ctx, []store.Doc{{Kind: "app_operation", ID: op.OperationID, Workspace: op.WorkspaceID, Value: op, Expected: &revision}, {Kind: "app_source", ID: op.SourceID, Workspace: op.WorkspaceID, Value: source, Expected: &sourceRevision}}, "device.app_dispatching", op.OperationID, nil)
	}
	lock.Unlock()
	if err != nil {
		if _, closeErr := a.closeAppSource(context.Background(), source.Binding, nil); closeErr == nil {
			canCleanup = true
			_, settleErr := a.settleAppOperation(op, "", rejectAfterCleanup(err))
			return settleErr
		} else {
			_, settleErr := a.settleAppOperation(op, "", err)
			return settleErr
		}
	}
	if err = a.AppSources.Dispatch(ctx, source.Binding); err != nil {
		_, settleErr := a.settleAppOperation(op, "", err)
		return settleErr
	}
	return a.awaitAppSource(ctx, op, source)
}

func (a *Authority) awaitAppSource(ctx context.Context, op contracts.AppOperation, source appSourceRecord) error {
	for {
		snapshot, err := a.AppSources.Inspect(ctx, source.Binding)
		if err != nil {
			_, settleErr := a.settleAppOperation(op, "", err)
			return settleErr
		}
		if snapshot.Journal.Result != nil && snapshot.Closed {
			if snapshot.Journal.Result.Outcome == "unknown" {
				_, settleErr := a.settleAppOperation(op, "", errors.New(snapshot.Journal.Result.ErrorCode))
				return settleErr
			}
			_, importErr := a.importAppResult(context.Background(), op, source, snapshot)
			if importErr != nil {
				_, settleErr := a.settleAppOperation(op, "", importErr)
				return errors.Join(importErr, settleErr)
			}
			return nil
		}
		if snapshot.Closed {
			_, settleErr := a.settleAppOperation(op, "", errors.New("APP_EXECUTION_SOURCE_EXITED_WITHOUT_RESULT"))
			return settleErr
		}
		select {
		case <-ctx.Done():
			_, settleErr := a.settleAppOperation(op, "", ctx.Err())
			return settleErr
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// This path is for pre-dispatch refusal and unknown marking only. Actual
// terminal tool results are imported from the original source in app_recovery.
func (a *Authority) settleAppOperation(op contracts.AppOperation, proof string, effectErr error) (contracts.AppOperation, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lock := a.lane(op.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	var stored contracts.AppOperation
	or, err := a.Store.GetInWorkspace(ctx, "app_operation", op.OperationID, op.WorkspaceID, &stored)
	if err != nil {
		return op, err
	}
	if stored.State != "preparing" && stored.State != "dispatching" {
		return stored, nil
	}
	var d contracts.Device
	dr, err := a.Store.Get(ctx, "device", op.DeviceID, &d)
	if err != nil {
		return stored, err
	}
	var h contracts.Hold
	hr, err := a.Store.GetInWorkspace(ctx, "hold", stored.HoldID, op.WorkspaceID, &h)
	if err != nil {
		return stored, err
	}
	var closure contracts.ResourceClosure
	cr, err := a.Store.GetInWorkspace(ctx, "closure", op.OperationID, op.WorkspaceID, &closure)
	if err != nil {
		return stored, err
	}
	if d.HoldID != stored.HoldID || h.OwnerKind != "management" || h.OwnerID != stored.OperationID || h.State != "active" {
		return stored, errors.New("APP_OPERATION_OWNER_CHANGED")
	}
	if stored.SourceID != "" {
		source, sourceErr := a.appSource(ctx, stored)
		if sourceErr != nil {
			return stored, sourceErr
		}
		var rejected *providers.AppRejected
		if source.Native != nil && errors.As(effectErr, &rejected) {
			var input contracts.NativeInput
			_, inputErr := a.Store.GetInWorkspace(ctx, "input", source.Native.InputID, stored.WorkspaceID, &input)
			if inputErr == nil {
				return stored, errors.New("APP_NATIVE_INPUT_ALREADY_ADMITTED")
			}
			if !errors.Is(inputErr, store.ErrNotFound) {
				return stored, inputErr
			}
		}
		if !sameRecoveryGeneration(source.Binding.Spec.Device, d) {
			return stored, errors.New("APP_OPERATION_OWNER_OR_GENERATION_CHANGED")
		}
	}
	var rejected *providers.AppRejected
	stored.UpdatedAt, stored.ErrorCode = store.Now(), appErrorCode(effectErr)
	stored.AppID, stored.ArtifactHash = op.AppID, op.ArtifactHash
	if errors.As(effectErr, &rejected) {
		stored.State, stored.Proof, stored.Resolution = "rejected_before_effect", "rejected-before-tool:"+stored.ErrorCode, "not_dispatched"
		h.State, h.ReleaseProof = "released", stored.Proof
		d.HoldID = ""
		closure.Status, closure.ProofRef = "closed", stored.Proof
	} else {
		stored.State, stored.Resolution = "failed", "unresolved"
		stored.Proof = "failed:" + stored.ErrorCode
		h.State, h.ReleaseProof = "released", stored.Proof
		d.HoldID = ""
		closure.Status, closure.ProofRef, closure.Reason = "closed", stored.Proof, stored.ErrorCode
	}
	err = a.Store.Batch(ctx, []store.Doc{{Kind: "app_operation", ID: stored.OperationID, Workspace: stored.WorkspaceID, Value: stored, Expected: &or}, {Kind: "hold", ID: h.HoldID, Workspace: stored.WorkspaceID, Value: h, Expected: &hr}, {Kind: "device", ID: d.DeviceID, Value: d, Expected: &dr}, {Kind: "closure", ID: stored.OperationID, Workspace: stored.WorkspaceID, Value: closure, Expected: &cr}}, "device.app_result", stored.OperationID, map[string]any{"state": stored.State})
	return stored, err
}

func appErrorCode(err error) string {
	if err == nil {
		return "APP_TOOL_RECEIPT_UNCONFIRMED"
	}
	if code := errs.CodeOf(err); code != "" {
		return code
	}
	return "APP_TOOL_RECEIPT_UNCONFIRMED"
}

// The opened descriptor, not a mutable draft path, supplies the exact package
// sent to the tool. No package bytes or source file path enter ordinary history.
func (a *Authority) freezeAppArtifact(ctx context.Context, workspace, platform, source, destination string) (string, string, int64, func() error, error) {
	noop := func() error { return nil }
	var scope *os.Root
	relative := ""
	if workspace != "" {
		var ws contracts.Workspace
		if _, err := a.Store.Get(ctx, "workspace", workspace, &ws); err != nil {
			return "", "", 0, noop, err
		}
		root, err := filepath.EvalSymlinks(ws.Root)
		if err != nil {
			return "", "", 0, noop, err
		}
		if !filepath.IsAbs(source) {
			source = filepath.Join(root, source)
		}
		resolved, err := filepath.EvalSymlinks(source)
		if err != nil {
			return "", "", 0, noop, err
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", "", 0, noop, errors.New("APP_ARTIFACT_OUTSIDE_WORKSPACE")
		}
		scope, err = os.OpenRoot(root)
		if err != nil {
			return "", "", 0, noop, err
		}
		defer scope.Close()
		relative = rel
		source = resolved
	}
	ext := map[string]string{"android": ".apk", "ios": ".ipa", "harmony": ".hap"}[platform]
	if ext == "" || !filepath.IsAbs(source) || filepath.Ext(source) != ext {
		return "", "", 0, noop, errors.New("APP_ARTIFACT_TYPE_OR_PATH_INVALID")
	}
	// Reject FIFOs/devices before opening: a malicious path must not block
	// indefinitely or turn package validation into a stream reader.
	metadata, err := os.Lstat(source)
	if err != nil || !metadata.Mode().IsRegular() {
		return "", "", 0, noop, errors.New("APP_ARTIFACT_TYPE_OR_PATH_INVALID")
	}
	var input *os.File
	if scope != nil {
		// Root also confines parent-directory resolution during open; checking
		// only the resolved path leaves a symlink-swap race in its ancestors.
		input, err = scope.OpenFile(relative, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	} else {
		input, err = os.OpenFile(source, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	}
	if err != nil {
		return "", "", 0, noop, errors.New("APP_ARTIFACT_UNREADABLE")
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil || !os.SameFile(metadata, info) || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 2<<30 {
		return "", "", 0, noop, errors.New("APP_ARTIFACT_TYPE_OR_BUDGET")
	}
	hash, size, created, err := copyFrozenAppArtifact(ctx, input, destination)
	cleanup := func() error {
		if !created {
			return nil
		}
		err := os.Remove(destination)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err != nil {
		return "", "", 0, cleanup, err
	}
	return destination, hash, size, cleanup, nil
}

// The caller persists SourceID and this exact path before creating any bytes.
func (a *Authority) appArtifactPath(sourceID, platform string) (string, error) {
	ext := map[string]string{"android": ".apk", "ios": ".ipa", "harmony": ".hap"}[platform]
	if ext == "" || sourceID == "" || strings.ContainsAny(sourceID, "/\\. \t\r\n\x00") {
		return "", errors.New("APP_ARTIFACT_SOURCE_INVALID")
	}
	return filepath.Join(a.Store.Root, "app-artifacts", sourceID+ext), nil
}

// One opened descriptor supplies the bytes. O_EXCL prevents replay or adopting
// a previous owner's partial file; failures retain that exact owned path for
// the admitting lifecycle's cleanup/recovery.
func copyFrozenAppArtifact(ctx context.Context, input *os.File, destination string) (string, int64, bool, error) {
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 2<<30 {
		return "", 0, false, errors.New("APP_ARTIFACT_TYPE_OR_BUDGET")
	}
	if !filepath.IsAbs(destination) || filepath.Clean(destination) != destination {
		return "", 0, false, errors.New("APP_ARTIFACT_DESTINATION_INVALID")
	}
	folder := filepath.Dir(destination)
	if err = os.MkdirAll(folder, 0700); err != nil {
		return "", 0, false, err
	}
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", 0, false, err
	}
	dir, err := os.Open(folder)
	if err != nil {
		output.Close()
		return "", 0, true, err
	}
	defer dir.Close()
	if err = dir.Sync(); err != nil {
		output.Close()
		return "", 0, true, err
	}
	hash := sha256.New()
	buffer := make([]byte, 128<<10)
	remaining := info.Size()
	for remaining > 0 && err == nil {
		if err = ctx.Err(); err != nil {
			break
		}
		var n int
		n, err = input.Read(buffer[:min(int64(len(buffer)), remaining)])
		if n > 0 {
			_, writeErr := io.MultiWriter(output, hash).Write(buffer[:n])
			if writeErr != nil {
				err = writeErr
			}
			remaining -= int64(n)
		}
		if err == io.EOF && remaining == 0 {
			err = nil
		}
	}
	if err == nil {
		var extra [1]byte
		n, readErr := input.Read(extra[:])
		if n != 0 || readErr != io.EOF {
			err = errors.New("APP_ARTIFACT_CHANGED_DURING_COPY")
		}
	}
	if err == nil {
		err = output.Sync()
	}
	if closeErr := output.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = dir.Sync()
	}
	if err != nil {
		return "", 0, true, err
	}
	return hex.EncodeToString(hash.Sum(nil)), info.Size(), true, nil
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
	if stored.State != "preparing" && stored.State != "dispatching" && stored.State != "unknown" && stored.State != "failed" {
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
