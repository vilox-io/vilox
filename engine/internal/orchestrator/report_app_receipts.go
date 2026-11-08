package orchestrator

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"time"

	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

type runAppReceipt struct {
	RunID       string                     `json:"runId"`
	WorkspaceID string                     `json:"workspaceId"`
	Receipt     contracts.ReportAppReceipt `json:"receipt"`
}

// These read projections use the original owners' exported binding types. No
// platform command or current inventory query is part of report construction.
type reportManagementSource struct {
	Binding       appsource.Binding `json:"binding"`
	Artifact      string            `json:"artifact"`
	ArtifactState string            `json:"artifactState"`
	ArtifactHash  string            `json:"artifactHash"`
	ArtifactSize  int64             `json:"artifactSize"`
}

type reportNativeSource struct {
	Spec       providers.LifecycleSourceSpec        `json:"spec"`
	Binding    providers.LifecycleSourceBinding     `json:"binding"`
	Phase      string                               `json:"phase"`
	Inspection *providers.LifecycleSourceInspection `json:"inspection"`
	Artifact   struct {
		State    string `json:"state"`
		Path     string `json:"path"`
		Original string `json:"original"`
		Hash     string `json:"hash"`
		Size     int64  `json:"size"`
	} `json:"artifact"`
}

type appHistoryEntry struct {
	at        time.Time
	workspace string
	operation *contracts.AppOperation
	input     *contracts.NativeInput
}

func (o *Orchestrator) recordAttemptAppReceipt(ctx context.Context, r contracts.Run, a contracts.Attempt, d contracts.Device, app string, reinstall bool) error {
	var revision int64
	var value contracts.ReportAppReceipt
	var current contracts.Attempt
	_, _, err := o.Store.Snapshot(ctx, func(read context.Context) (any, error) {
		var err error
		revision, err = o.Store.GetInWorkspace(read, "attempt", a.AttemptID, r.WorkspaceID, &current)
		if err != nil {
			return nil, err
		}
		var device contracts.Device
		_, err = o.Store.Get(read, "device", d.DeviceID, &device)
		if err != nil {
			return nil, err
		}
		if current.AttemptID != a.AttemptID || current.RunID != r.RunID || a.RunID != r.RunID ||
			current.DeviceID != d.DeviceID || a.DeviceID != d.DeviceID || !contains(r.DeviceIDs, d.DeviceID) ||
			current.Lifecycle != "running" || current.SealedAt != "" || current.HoldID != a.HoldID ||
			current.EpochAtStart != a.EpochAtStart || current.SessionIDAtStart != a.SessionIDAtStart ||
			device.HoldID != a.HoldID || device.Epoch != a.EpochAtStart || device.SessionID != a.SessionIDAtStart ||
			device.Platform != d.Platform || device.PlatformIdentityRef != d.PlatformIdentityRef {
			return nil, errors.New("ATTEMPT_APP_RECEIPT_IDENTITY_MISMATCH")
		}
		value = contracts.ReportAppReceipt{AttemptID: a.AttemptID, DeviceID: d.DeviceID, Platform: d.Platform, TargetAppID: app, Phase: "attempt_start", CapturedAt: store.Now(), Status: "unknown", DevicePackageBytes: "unverified", Reason: "No matching Engine installation history was recorded before this attempt."}
		if app == "" {
			value.Reason = "The frozen definition does not declare a target App; installed package identity is unknown."
			return nil, nil
		}
		return nil, o.bindAppHistory(read, r.WorkspaceID, d, &value)
	})
	if err != nil {
		return err
	}
	if reinstall {
		value.Reason += " This attempt declares reinstall after this snapshot; this start history does not prove the package installed by that reset."
	}
	if err := contracts.Validate("ReportAppReceipt", value); err != nil {
		return err
	}
	doc := runAppReceipt{RunID: r.RunID, WorkspaceID: r.WorkspaceID, Receipt: value}
	// This publishes the history read in Snapshot, not permission for native
	// input. Later device facts cannot invalidate that captured history.
	return o.Store.Batch(ctx, []store.Doc{
		{Kind: "attempt", ID: a.AttemptID, Workspace: r.WorkspaceID, Value: current, Expected: &revision},
		{Kind: "run_app_receipt", ID: a.AttemptID, Workspace: r.WorkspaceID, Value: doc, CreateOnly: true},
	}, "attempt.app_receipt", a.AttemptID, nil)
}

func (o *Orchestrator) bindAppHistory(ctx context.Context, workspace string, d contracts.Device, value *contracts.ReportAppReceipt) error {
	history := []appHistoryEntry{}
	rows, err := o.Store.AppInstallHistory(ctx, d.DeviceID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		entry := appHistoryEntry{workspace: row.Workspace}
		switch row.Kind {
		case "app_operation":
			var op contracts.AppOperation
			if err = contracts.DecodeJSON(row.Body, &op); err != nil {
				return err
			}
			if op.OperationID != row.ID || op.WorkspaceID != row.Workspace {
				value.Reason = "Installation history has an invalid persisted owner binding."
				return nil
			}
			if op.Resolution == "not_dispatched" {
				continue
			}
			// Unresolved installs may not have reached package-identity parsing.
			// Their caller-supplied AppID cannot exclude this target.
			if op.AppID != value.TargetAppID && (op.Action != "install" || op.Resolution == "terminal_ok" || op.Resolution == "terminal_error") {
				continue
			}
			entry.operation = &op
		case "input":
			var input contracts.NativeInput
			if err = contracts.DecodeJSON(row.Body, &input); err != nil {
				return err
			}
			if input.InputID != row.ID {
				value.Reason = "Installation history has an invalid persisted input binding."
				return nil
			}
			if input.Settlement == "rejected_before_effect" || input.Settlement == "not_sent" {
				continue
			}
			params, _ := input.Payload.(map[string]any)
			if app, _ := params["app"].(string); app != "" && app != value.TargetAppID {
				continue
			}
			entry.input = &input
		}
		at, parseErr := time.Parse(time.RFC3339Nano, row.CreatedAt)
		if parseErr != nil {
			value.Reason = "Installation history has no reliable persistence time; package provenance is unknown."
			return nil
		}
		entry.at = at
		history = append(history, entry)
	}
	if len(history) == 0 {
		return nil
	}
	sort.Slice(history, func(i, j int) bool { return history[i].at.Before(history[j].at) })
	last := history[len(history)-1]
	captured, _ := time.Parse(time.RFC3339Nano, value.CapturedAt)
	if last.at.After(captured) || len(history) > 1 && last.at.Equal(history[len(history)-2].at) {
		value.Reason = "Installation history cannot be ordered unambiguously before this snapshot."
		return nil
	}
	if last.workspace != "" && last.workspace != workspace {
		value.Reason = "The latest installation change belongs to another workspace; no source details are disclosed."
		return nil
	}
	if last.operation != nil {
		return o.bindManagementAppHistory(ctx, d, *last.operation, value)
	}
	return o.bindNativeAppHistory(ctx, workspace, last.workspace, d, *last.input, value)
}

func (o *Orchestrator) bindManagementAppHistory(ctx context.Context, d contracts.Device, op contracts.AppOperation, value *contracts.ReportAppReceipt) error {
	if op.Action != "install" || op.AppID != value.TargetAppID || op.Resolution != "terminal_ok" || (op.State != "settled_ok" && op.State != "unknown") || op.SourceID == "" || op.ReceiptID == "" {
		value.Reason = "The latest installation change has no confirmed successful install receipt; earlier success is not substituted."
		return nil
	}
	var source reportManagementSource
	if _, err := o.Store.GetInWorkspace(ctx, "app_source", op.SourceID, op.WorkspaceID, &source); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		value.Reason = "The original installation source is unavailable."
		return nil
	}
	var receipt contracts.ReportAppExecutionReceipt
	if _, err := o.Store.GetInWorkspace(ctx, "app_execution_receipt", op.ReceiptID, op.WorkspaceID, &receipt); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		value.Reason = "The original installation execution receipt is unavailable."
		return nil
	}
	s := source.Binding.Spec
	if s.SourceID != op.SourceID || s.OperationID != op.OperationID || s.WorkspaceID != op.WorkspaceID ||
		s.PrincipalID != op.PrincipalID || s.HoldID != op.HoldID || s.Device.HoldID != op.HoldID ||
		s.RequestHash != op.RequestHash || s.Deadline != op.Deadline || s.Retire != nil ||
		!sameAppReceiptDevice(s.Device, d) || s.Request.Action != "install" || s.Request.AppID != op.AppID ||
		source.Artifact == "" || s.Request.Artifact != source.Artifact || source.ArtifactState != "ready" ||
		source.ArtifactHash != op.ArtifactHash || !appReceiptHash(source.ArtifactHash) || source.ArtifactSize <= 0 {
		value.Reason = "The original install source does not match the operation's device, App, frozen package bytes and owner."
		return nil
	}
	if receipt.ReceiptID != op.ReceiptID || receipt.ReceiptID != "app_receipt_"+op.SourceID ||
		receipt.OperationID != op.OperationID || receipt.SourceID != op.SourceID || receipt.WorkspaceID != op.WorkspaceID ||
		receipt.PrincipalID != op.PrincipalID || receipt.DeviceID != op.DeviceID || receipt.HoldID != op.HoldID ||
		receipt.Outcome != "settled_ok" || receipt.Proof == "" || receipt.ErrorCode != "" {
		value.Reason = "The original install source and successful receipt do not have a matching device, App, bytes and owner binding."
		return nil
	}
	value.Status, value.SourceKind = "recorded", "management"
	value.Operation, value.Receipt = op, receipt
	value.Source = contracts.ReportAppInstallSource{SourceID: op.SourceID, OperationID: op.OperationID, DeviceID: d.DeviceID, Platform: d.Platform, PlatformIdentityRef: d.PlatformIdentityRef, RequestHash: op.RequestHash, AppID: op.AppID, ArtifactHash: source.ArtifactHash, ArtifactSize: strconv.FormatInt(source.ArtifactSize, 10)}
	value.Reason = "An existing Engine management install receipt and its frozen input package identity were recorded at attempt start. This is installation history; current device package bytes and App version are unverified."
	return nil
}

func (o *Orchestrator) bindNativeAppHistory(ctx context.Context, workspace, sourceWorkspace string, d contracts.Device, input contracts.NativeInput, value *contracts.ReportAppReceipt) error {
	var raw json.RawMessage
	if _, err := o.Store.GetInWorkspace(ctx, "native_lifecycle_source", input.InputID, sourceWorkspace, &raw); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return o.bindDefinitionAppHistory(ctx, workspace, sourceWorkspace, d, input, value)
		}
		return err
	}
	var source reportNativeSource
	if contracts.DecodeJSON(raw, &source) != nil {
		value.Reason = "The original native lifecycle source is invalid; another source is not substituted."
		return nil
	}
	s := source.Spec
	if s.WorkspaceID != workspace || s.WorkspaceID != sourceWorkspace {
		value.Reason = "The native installation source does not match the recorded workspace; no source details are disclosed."
		return nil
	}
	inspection := source.Inspection
	params, _ := input.Payload.(map[string]any)
	if params == nil {
		value.Reason = "The latest native installation has no original request payload."
		return nil
	}
	command := s.Command
	expectedParams := maps.Clone(params)
	expectedParams["artifact"] = source.Artifact.Path
	if source.Phase != "closed" || source.Artifact.State != "owned" || !appReceiptHash(source.Artifact.Hash) ||
		source.Artifact.Size <= 0 || source.Artifact.Path == "" || source.Artifact.Original == "" ||
		params["artifact"] != source.Artifact.Original || params["app"] != value.TargetAppID ||
		input.Settlement != "settled_ok" || input.CertaintyMode != "verified_tool_receipt" {
		value.Reason = "The latest native change is not a closed successful install with its original frozen package bytes."
		return nil
	}
	if !sameAppReceiptDevice(s.Device, d) || s.SourceID == "" || s.HoldID != input.HoldID ||
		s.Device.HoldID != input.HoldID || s.OwnerID != input.OwnerID || s.AttemptID != input.AttemptID ||
		s.RequestHash != input.PayloadHash || input.DeviceID != s.Device.DeviceID || input.Epoch != s.Device.Epoch ||
		input.SessionID != s.Device.SessionID || command.RequestID != input.InputID || command.SessionID != input.SessionID ||
		command.Sequence != input.Sequence || command.ProtocolVersion != contracts.NativeProtocolVersion ||
		command.Operation != input.Operation || !reflect.DeepEqual(command.Params, expectedParams) {
		value.Reason = "The latest native install source does not match the original input, request, device and owner."
		return nil
	}
	if !reflect.DeepEqual(source.Binding.Spec, s) || source.Binding.Kind == "" || !source.Binding.Ready ||
		source.Binding.State["artifactPath"] != source.Artifact.Path || source.Binding.State["artifactHash"] != source.Artifact.Hash ||
		source.Binding.State["artifactSize"] != strconv.FormatInt(source.Artifact.Size, 10) || inspection == nil ||
		!inspection.ProducerClosed || !inspection.MaterialClosed || !reflect.DeepEqual(inspection.Binding, source.Binding) ||
		inspection.Receipt == nil || !reflect.DeepEqual(*inspection.Receipt, input.Receipt) {
		value.Reason = "The latest native install binding, original receipt and source closure do not match."
		return nil
	}
	receipt := *inspection.Receipt
	// Native receipt time may come from the device clock. The Store snapshot,
	// rather than comparing that clock with Engine wall time, proves availability.
	if !appHistoryNativeReceipt(input) {
		value.Reason = "The latest native install has no matching complete successful platform receipt."
		return nil
	}
	value.Status, value.SourceKind = "recorded", "native"
	value.NativeInput = input
	value.NativeSource = contracts.ReportNativeAppInstallSource{OriginKind: "lifecycle_source", SourceID: s.SourceID, InputID: input.InputID, DeviceID: d.DeviceID, Platform: d.Platform, PlatformIdentityRef: d.PlatformIdentityRef, RequestHash: s.RequestHash, AppID: value.TargetAppID, ArtifactHash: source.Artifact.Hash, ArtifactSize: strconv.FormatInt(source.Artifact.Size, 10), Receipt: receipt}
	value.Reason = "An existing closed Engine native install receipt and its frozen input package identity were recorded at attempt start. This is installation history; current device package bytes and App version are unverified."
	return nil
}

// ToolExecutor installs do not have a LifecycleSource. Their original run owns
// the immutable definition and deterministic install asset selected before
// dispatch. This projects those facts and the original receipt, never a newly
// invented source/inspection or a read of the current package.
func (o *Orchestrator) bindDefinitionAppHistory(ctx context.Context, workspace, sourceWorkspace string, d contracts.Device, input contracts.NativeInput, value *contracts.ReportAppReceipt) error {
	value.Reason = "The latest native installation has no matching original run, frozen definition and successful receipt; earlier success is not substituted."
	if sourceWorkspace != workspace || !appHistoryNativeReceipt(input) {
		return nil
	}
	params, ok := input.Payload.(map[string]any)
	if !ok || params["app"] != value.TargetAppID || (input.Operation != "install" && !(input.Operation == "reset" && params["mode"] == "reinstall")) {
		return nil
	}
	var hold contracts.Hold
	if found, err := o.appHistoryDocument(ctx, "hold", input.HoldID, workspace, &hold); err != nil || !found {
		return err
	}
	if hold.HoldID != input.HoldID || hold.WorkspaceID != workspace || hold.OwnerKind != "run" ||
		hold.OwnerID != input.OwnerID || hold.DeviceID != input.DeviceID || hold.Epoch != input.Epoch {
		return nil
	}
	var run contracts.Run
	if found, err := o.appHistoryDocument(ctx, "run", hold.OwnerID, workspace, &run); err != nil || !found {
		return err
	}
	if run.RunID != input.OwnerID || run.WorkspaceID != workspace || run.DefinitionHash == "" || !contains(run.DeviceIDs, input.DeviceID) {
		return nil
	}
	var scope RunNativeScope
	if found, err := o.appHistoryDocument(ctx, "run_native_scope", run.RunID, workspace, &scope); err != nil || !found {
		return err
	}
	if scope.RunID != run.RunID || scope.WorkspaceID != workspace {
		return nil
	}
	matched := 0
	for _, original := range scope.Holds {
		if original.HoldID == hold.HoldID || original.DeviceID == input.DeviceID {
			if original.HoldID != hold.HoldID || original.DeviceID != input.DeviceID || original.Epoch != input.Epoch {
				return nil
			}
			matched++
		}
	}
	if matched != 1 {
		return nil
	}
	var selected runDeviceSnapshot
	if found, err := o.appHistoryDocument(ctx, "run_device_snapshot", deviceSnapshotID(run.RunID, "selection", input.DeviceID), workspace, &selected); err != nil || !found {
		return err
	}
	originalDevice := selected.Snapshot.Device
	if selected.RunID != run.RunID || selected.WorkspaceID != workspace || selected.Snapshot.Phase != "selection" ||
		selected.Snapshot.AttemptID != "" || selected.Snapshot.CapturedAt == "" || !sameAppReceiptDevice(originalDevice, d) || originalDevice.DeviceID != input.DeviceID {
		return nil
	}
	definitionHash := run.DefinitionHash
	if input.AttemptID != "" {
		var attempt contracts.Attempt
		if found, err := o.appHistoryDocument(ctx, "attempt", input.AttemptID, workspace, &attempt); err != nil || !found {
			return err
		}
		if !contains(run.AttemptIDs, input.AttemptID) || attempt.AttemptID != input.AttemptID || attempt.RunID != run.RunID ||
			attempt.DeviceID != input.DeviceID || attempt.HoldID != input.HoldID || attempt.EpochAtStart != input.Epoch || attempt.DefinitionHash != run.DefinitionHash {
			return nil
		}
		if run.Kind == "exploration" {
			var exploration ExplorationDefinition
			if found, err := o.appHistoryDocument(ctx, "exploration_definition", run.DefinitionHash, workspace, &exploration); err != nil || !found {
				return err
			}
			if o.validateExplorationDefinition(workspace, run.DefinitionHash, exploration) != nil || exploration.Execution == nil {
				return nil
			}
			definitionHash = exploration.Execution.Definition.DefinitionHash
		}
	} else if input.Operation != "install" {
		return nil
	}
	var definition workersup.Definition
	if found, err := o.appHistoryDocument(ctx, "definition", definitionHash, workspace, &definition); err != nil || !found {
		return err
	}
	if definition.DefinitionHash != definitionHash || definition.WorkspaceID != workspace || definition.SnapshotHash == "" ||
		workersup.DefinitionIdentity(workspace, definition.SnapshotHash, definition.Config["frozenInstallArtifacts"]) != definitionHash || frozenApp(definition, originalDevice.Platform) != value.TargetAppID {
		return nil
	}
	asset, err := contracts.InstallArtifactFor(definition.Config, originalDevice)
	if err != nil || asset == nil {
		return nil
	}
	raw, err := json.Marshal(asset)
	if err != nil {
		return err
	}
	var artifact contracts.FrozenInstallArtifact
	if contracts.DecodeJSON(raw, &artifact) != nil || params["artifact"] != filepath.Join(o.Store.Root, "install-assets", artifact.Sha256+artifact.Extension) {
		return nil
	}
	// Both run.install and Engine-owned reset explicitly pass an empty source
	// observation ID. A request with any other identity cannot claim this origin.
	identity, err := json.Marshal(map[string]any{"operation": input.Operation, "params": params, "observationId": ""})
	if err != nil || digest.Hash(identity) != input.PayloadHash {
		return nil
	}
	value.Status, value.SourceKind, value.NativeInput = "recorded", "native", input
	value.NativeSource = contracts.ReportNativeAppInstallSource{OriginKind: "frozen_definition", RunID: run.RunID, DefinitionHash: definition.DefinitionHash, FrozenArtifact: artifact, InputID: input.InputID, DeviceID: input.DeviceID, Platform: originalDevice.Platform, PlatformIdentityRef: originalDevice.PlatformIdentityRef, RequestHash: input.PayloadHash, AppID: value.TargetAppID, ArtifactHash: artifact.Sha256, ArtifactSize: artifact.Size, Receipt: input.Receipt}
	value.Reason = "An existing Engine native install receipt was bound to its original run and immutable frozen definition package at attempt start. This origin has no LifecycleSource inspection; current device package bytes and App version are unverified."
	return nil
}

func (o *Orchestrator) appHistoryDocument(ctx context.Context, kind, id, workspace string, value any) (bool, error) {
	var raw json.RawMessage
	_, err := o.Store.GetInWorkspace(ctx, kind, id, workspace, &raw)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return contracts.DecodeJSON(raw, value) == nil, nil
}

func appHistoryNativeReceipt(input contracts.NativeInput) bool {
	receipt := input.Receipt
	return input.Settlement == "settled_ok" && !input.Partial && input.CertaintyMode == "verified_tool_receipt" &&
		receipt.InputID == input.InputID && receipt.PayloadHash == input.PayloadHash && receipt.Epoch == input.Epoch &&
		(receipt.Seq == "" || receipt.Seq == input.Sequence) && receipt.SessionID == input.SessionID &&
		receipt.Outcome == "native_settled_ok" && receipt.Source == "verified_tool_receipt" &&
		receipt.TerminalBasis != "" && !receipt.ActiveContact && !receipt.Partial
}

func sameAppReceiptDevice(original, current contracts.Device) bool {
	return original.DeviceID == current.DeviceID && original.Platform == current.Platform && original.PlatformIdentityRef != "" && original.PlatformIdentityRef == current.PlatformIdentityRef
}

func appReceiptHash(hash string) bool {
	bytes, err := hex.DecodeString(hash)
	return err == nil && len(bytes) == 32 && hex.EncodeToString(bytes) == hash
}

func (o *Orchestrator) reportAppReceipts(ctx context.Context, r contracts.Run, attempts []contracts.Attempt) ([]contracts.ReportAppReceipt, error) {
	values := []contracts.ReportAppReceipt{}
	for _, a := range attempts {
		var value runAppReceipt
		_, err := o.Store.GetInWorkspace(ctx, "run_app_receipt", a.AttemptID, r.WorkspaceID, &value)
		if errors.Is(err, store.ErrNotFound) && len(a.Inputs) == 0 && (a.Lifecycle == "prepare_failed" || a.Lifecycle == "cancelled" || a.Lifecycle == "definition_mismatch" || a.Lifecycle == "host_interrupted") {
			continue
		}
		if errors.Is(err, store.ErrNotFound) {
			return nil, errors.New("REPORT_ATTEMPT_APP_RECEIPT_REQUIRED")
		}
		if err != nil {
			return nil, err
		}
		x := value.Receipt
		if value.RunID != r.RunID || value.WorkspaceID != r.WorkspaceID || a.RunID != r.RunID || !contains(r.DeviceIDs, a.DeviceID) || x.AttemptID != a.AttemptID || x.DeviceID != a.DeviceID || x.Phase != "attempt_start" || x.CapturedAt == "" || x.DevicePackageBytes != "unverified" {
			return nil, errors.New("REPORT_APP_RECEIPT_IDENTITY_MISMATCH")
		}
		if err := contracts.Validate("ReportAppReceipt", x); err != nil {
			return nil, err
		}
		values = append(values, x)
	}
	return values, nil
}
