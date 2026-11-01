package recording

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/appsdk"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

type DraftWriter func(context.Context, string, string, string, string, string, map[string]any, *int64) (map[string]any, error)
type Service struct {
	Store     *store.Store
	Authority *authority.Authority
	SaveDraft DraftWriter
	SDK       *appsdk.Manager
}

func New(s *store.Store, a *authority.Authority, save DraftWriter) *Service {
	return &Service{Store: s, Authority: a, SaveDraft: save}
}

type session struct {
	contracts.RecordingSession
	Principal     string `json:"principal"`
	Owner         string `json:"owner"`
	Title         string `json:"title"`
	StopRequested bool   `json:"stopRequested"`
	Publishing    bool   `json:"publishing"`
	Failure       string `json:"failure,omitempty"`
}
type operation struct {
	RecordingID string                      `json:"recordingId"`
	Principal   string                      `json:"principal"`
	RequestHash string                      `json:"requestHash"`
	Step        contracts.RecordedStep      `json:"step"`
	Done        bool                        `json:"done"`
	ErrorCode   string                      `json:"errorCode,omitempty"`
	Assertion   *contracts.NativeWaitResult `json:"assertion,omitempty"`
	SDK         *contracts.AppSDKCallResult `json:"sdk,omitempty"`
	SDKScopeID  string                      `json:"sdkScopeId,omitempty"`
}
type Request struct {
	RecordingID, OperationID, Operation, ObservationID string
	Params                                             map[string]any
}

func (s *Service) read(ctx context.Context, ws, principal, id string) (session, int64, error) {
	var record session
	rev, err := s.Store.GetInWorkspace(ctx, "recording_session", id, ws, &record)
	if err == nil && record.Principal != principal {
		err = errors.New("FORBIDDEN")
	}
	return record, rev, err
}
func (s *Service) Start(ctx context.Context, ws, principal, holdID, title string) (contracts.RecordingSession, error) {
	var h contracts.Hold
	hr, err := s.Store.GetInWorkspace(ctx, "hold", holdID, ws, &h)
	if err != nil {
		return contracts.RecordingSession{}, err
	}
	if h.PrincipalID != principal || h.OwnerKind != "manual" {
		return contracts.RecordingSession{}, errors.New("FORBIDDEN")
	}
	var d contracts.Device
	dr, err := s.Store.Get(ctx, "device", h.DeviceID, &d)
	if err != nil {
		return contracts.RecordingSession{}, err
	}
	if h.State != "active" || d.HoldID != h.HoldID || d.Epoch != h.Epoch || d.Fenced || d.ActiveInputID != "" || d.SessionID == "" {
		return contracts.RecordingSession{}, errors.New("RECORDING_HOLD_UNAVAILABLE")
	}
	if title == "" {
		title = "录制草稿"
	}
	id := store.ID("recording")
	record := session{RecordingSession: contracts.RecordingSession{RecordingID: id, WorkspaceID: ws, DeviceID: h.DeviceID, HoldID: h.HoldID, Epoch: h.Epoch, SessionID: d.SessionID, State: "recording", Steps: []contracts.RecordedStep{}}, Principal: principal, Owner: h.OwnerID, Title: title}
	record.Source = Source(title, record.Steps)
	docs := []store.Doc{{Kind: "recording_session", ID: id, Workspace: ws, Value: record, CreateOnly: true}, {Kind: "recording_hold", ID: h.HoldID, Workspace: ws, Value: map[string]string{"recordingId": id}, CreateOnly: true}, {Kind: "hold", ID: h.HoldID, Workspace: ws, Expected: &hr, ReadOnly: true}, {Kind: "device", ID: d.DeviceID, Expected: &dr, ReadOnly: true}}
	err = s.Store.Batch(ctx, docs, "recording.started", id, nil)
	return record.RecordingSession, err
}
func (s *Service) original(ctx context.Context, record session, id string) (*contracts.NativeInput, error) {
	var input contracts.NativeInput
	_, err := s.Store.GetInWorkspace(ctx, "input", id, record.WorkspaceID, &input)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if input.InputID != id || input.HoldID != record.HoldID || input.OwnerID != record.Owner || input.DeviceID != record.DeviceID || input.Epoch != record.Epoch || input.SessionID != record.SessionID {
		return nil, errors.New("RECORDING_INPUT_IDENTITY_MISMATCH")
	}
	return &input, nil
}
func (s *Service) derive(ctx context.Context, record session) (session, *contracts.NativeInput, *contracts.NativeWaitResult, *contracts.AppSDKCallResult, error) {
	if record.PendingOperationID == "" {
		return record, nil, nil, nil, nil
	}
	var op operation
	_, err := s.Store.GetInWorkspace(ctx, "recording_operation", record.PendingOperationID, record.WorkspaceID, &op)
	if err != nil {
		return record, nil, nil, nil, err
	}
	if op.RecordingID != record.RecordingID || op.Principal != record.Principal {
		return record, nil, nil, nil, errors.New("FORBIDDEN")
	}
	input, err := s.original(ctx, record, record.PendingOperationID)
	if err != nil {
		return record, nil, nil, nil, err
	}
	confirmedMutation := input != nil && input.Settlement == "settled_ok"
	if op.Step.Operation == "app.sdk.call" && input != nil {
		// An input ID alone does not prove it belongs to this reservation.
		// The manager checks the exact persisted SDK session and request before
		// returning history. Its existing-input path cannot connect or replay.
		confirmedMutation = false
		if s.SDK != nil {
			value, queryErr := s.sdkCall(ctx, record.WorkspaceID, record, op.Step.OperationID, op.Step.Params)
			if value.Input == nil {
				return record, nil, nil, nil, queryErr
			}
			input = value.Input
			wire := value.Wire()
			op.SDK = &wire
			op.SDKScopeID = value.CoreSessionID
			op.Step.Params["expectedSDKDeviceId"] = value.SDKDeviceID
			confirmedMutation = input.Settlement == "settled_ok"
		}
	}
	confirmedRead := op.Done && op.SDK != nil && op.SDK.Effect == "read" && op.SDK.Dispatched && op.SDK.Settlement == "completed" && op.SDK.ErrorCode == ""
	success := confirmedMutation || op.Assertion != nil && op.Assertion.Status == "matched" || confirmedRead
	if success && op.ErrorCode == "" {
		step := op.Step
		if input != nil {
			step.InputID = input.InputID
		}
		record.Steps = append(append([]contracts.RecordedStep{}, record.Steps...), step)
		record.Source = Source(record.Title, record.Steps)
		record.PendingOperationID = ""
		record.ErrorCode = record.Failure
		if record.StopRequested {
			record.State = "stopping"
		}
	} else if op.Done && (input == nil || input.Settlement != "running" && input.Settlement != "interrupted") && (op.SDK == nil || op.SDK.Settlement != "unknown") {
		record.State = "incomplete"
		record.ErrorCode = "RECORDING_OPERATION_FAILED"
		record.Failure = record.ErrorCode
		record.PendingOperationID = ""
	} else {
		record.State = "incomplete"
		record.ErrorCode = "RECORDING_OPERATION_UNCONFIRMED"
	}
	return record, input, op.Assertion, op.SDK, nil
}
func (s *Service) Status(ctx context.Context, ws, principal, id string) (contracts.RecordingSession, error) {
	record, _, err := s.read(ctx, ws, principal, id)
	if err != nil {
		return record.RecordingSession, err
	}
	record, _, _, _, err = s.derive(ctx, record)
	if err == nil {
		record, err = s.currentSession(ctx, record)
	}
	return record.RecordingSession, err
}

// A recording is bound to one real manual owner and native generation. Status
// reads those exact rows, including after MCP EOF/revoke, without recreating a
// hold or turning a pending original operation into a new dispatch.
func (s *Service) currentSession(ctx context.Context, record session) (session, error) {
	if record.State == "stopped" || record.Publishing {
		return record, nil
	}
	var h contracts.Hold
	_, he := s.Store.GetInWorkspace(ctx, "hold", record.HoldID, record.WorkspaceID, &h)
	var d contracts.Device
	_, de := s.Store.Get(ctx, "device", record.DeviceID, &d)
	if he != nil && !errors.Is(he, store.ErrNotFound) || de != nil && !errors.Is(de, store.ErrNotFound) {
		return record, errors.Join(he, de)
	}
	if he != nil || de != nil || h.PrincipalID != record.Principal || h.OwnerID != record.Owner || h.OwnerKind != "manual" || h.State != "active" ||
		h.Epoch != record.Epoch || h.DeviceID != record.DeviceID || d.HoldID != record.HoldID || d.Epoch != record.Epoch || d.SessionID != record.SessionID || d.Fenced {
		record.State = "incomplete"
		if record.Failure == "" {
			record.Failure = "RECORDING_HOLD_CHANGED"
		}
		record.ErrorCode = record.Failure
	}
	return record, nil
}
func (s *Service) Input(ctx context.Context, ws, principal string, request Request) (contracts.RecordingInputResult, error) {
	record, revision, err := s.read(ctx, ws, principal, request.RecordingID)
	if err != nil {
		return contracts.RecordingInputResult{}, err
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return contracts.RecordingInputResult{}, err
	}
	hash := digest.Hash(raw)
	var old operation
	_, err = s.Store.Get(ctx, "recording_operation", request.OperationID, &old)
	if err == nil {
		if old.RecordingID != record.RecordingID || old.Principal != principal || old.RequestHash != hash {
			return contracts.RecordingInputResult{}, errors.New("RECORDING_OPERATION_ID_CONFLICT")
		}
		view, input, assertion, sdk, e := s.derive(ctx, record)
		if record.PendingOperationID != request.OperationID {
			input, assertion, sdk = nil, old.Assertion, old.SDK
		}
		if e == nil {
			view, e = s.currentSession(ctx, view)
		}
		if input == nil && e == nil {
			input, e = s.original(ctx, record, request.OperationID)
		}
		if sdk == nil {
			sdk = old.SDK
		}
		if assertion == nil {
			assertion = old.Assertion
		}
		return response(view, input, assertion, sdk), e
	}
	if !errors.Is(err, store.ErrNotFound) {
		return contracts.RecordingInputResult{}, err
	}
	record, err = s.currentSession(ctx, record)
	if err != nil {
		return contracts.RecordingInputResult{}, err
	}
	if record.State != "recording" || record.StopRequested || record.PendingOperationID != "" {
		return contracts.RecordingInputResult{}, errors.New("RECORDING_NOT_ADMITTING")
	}
	var hold contracts.Hold
	if _, err = s.Store.GetInWorkspace(ctx, "hold", record.HoldID, ws, &hold); err != nil {
		return contracts.RecordingInputResult{}, err
	}
	if hold.PrincipalID != principal || hold.OwnerKind != "manual" || hold.Epoch != record.Epoch || hold.State != "active" {
		return contracts.RecordingInputResult{}, errors.New("RECORDING_HOLD_CHANGED")
	}
	var observation contracts.Observation
	if request.ObservationID == "" && request.Operation != "launch" && request.Operation != "terminate" && request.Operation != "app.sdk.call" {
		return contracts.RecordingInputResult{}, errors.New("RECORDING_OBSERVATION_REQUIRED")
	}
	if request.ObservationID != "" {
		_, err = s.Store.GetInWorkspace(ctx, "observation", request.ObservationID, ws, &observation)
		if err != nil {
			return contracts.RecordingInputResult{}, err
		}
		if observation.DeviceID != record.DeviceID || observation.Epoch != record.Epoch || observation.SessionID != record.SessionID || observation.Origin.HoldID != record.HoldID || !observation.AfterSettled {
			return contracts.RecordingInputResult{}, errors.New("RECORDING_OBSERVATION_MISMATCH")
		}
	}
	params, err := normalize(request.Operation, request.Params, observation)
	if err != nil {
		return contracts.RecordingInputResult{}, err
	}
	if request.Operation == "app.sdk.call" && params["app"] == nil {
		var workspace contracts.Workspace
		var device contracts.Device
		if _, err = s.Store.GetInWorkspace(ctx, "workspace", ws, ws, &workspace); err != nil {
			return contracts.RecordingInputResult{}, err
		}
		if _, err = s.Store.Get(ctx, "device", record.DeviceID, &device); err != nil {
			return contracts.RecordingInputResult{}, err
		}
		params["app"] = workspace.Apps[device.Platform]
	}
	if len(record.Steps) >= 1000 {
		return contracts.RecordingInputResult{}, errors.New("RECORDING_STEP_LIMIT")
	}
	op := operation{RecordingID: record.RecordingID, Principal: principal, RequestHash: hash, Step: contracts.RecordedStep{OperationID: request.OperationID, Operation: request.Operation, Params: params}}
	record.PendingOperationID = request.OperationID
	if err = s.Store.Batch(ctx, []store.Doc{{Kind: "recording_session", ID: record.RecordingID, Workspace: ws, Expected: &revision, Value: record}, {Kind: "recording_operation", ID: request.OperationID, Workspace: ws, Value: op, CreateOnly: true}}, "recording.operation_reserved", record.RecordingID, nil); err != nil {
		return contracts.RecordingInputResult{}, err
	}
	guarded := authority.WithRecordingAdmission(ctx, ws, record.RecordingID, revision+1)
	var runErr error
	if request.Operation == "app.sdk.call" {
		value, e := s.sdkCall(guarded, ws, record, request.OperationID, params)
		runErr = e
		// Even an unknown reply belongs to this exact reservation. Persist it
		// before publishing a step or allowing Stop to create a draft.
		if value.SDKSessionID != "" {
			wire := value.Wire()
			op.SDK = &wire
			op.SDKScopeID = value.CoreSessionID
			op.Step.Params["expectedSDKDeviceId"] = value.SDKDeviceID
		}
	} else if request.Operation == "assert" {
		check := contracts.NativeWaitRequest{Selector: params["selector"], Condition: params["condition"].(string), Expected: params["expected"]}
		result, e := s.Authority.WaitNative(guarded, ws, record.HoldID, "", check)
		runErr = e
		op.Assertion = &result
	} else {
		wire := map[string]any{}
		for k, v := range params {
			wire[k] = v
		}
		app := observation.AppContext
		if request.Operation == "launch" || request.Operation == "terminate" {
			if explicit, ok := wire["app"].(string); ok {
				app = explicit
			}
			if app == "" {
				var w contracts.Workspace
				_, runErr = s.Store.GetInWorkspace(guarded, "workspace", ws, ws, &w)
				if runErr == nil {
					var d contracts.Device
					_, runErr = s.Store.Get(guarded, "device", record.DeviceID, &d)
					app = w.Apps[d.Platform]
				}
			}
			wire["app"] = app
			if runErr == nil {
				_, runErr = s.Authority.Input(guarded, ws, record.HoldID, "", request.OperationID, request.Operation, wire, request.ObservationID)
			}
		} else {
			action := map[string]any{"kind": request.Operation}
			act := map[string]any{"app": app, "action": action, "timeoutMs": 30000}
			switch request.Operation {
			case "tap", "type":
				act["target"] = map[string]any{"selector": params["selector"]}
				if request.Operation == "type" {
					action["text"] = params["text"]
					action["mode"] = "append"
					if params["replace"] == true {
						action["mode"] = "replace"
					}
				}
			case "key":
				action["key"] = params["key"]
			case "swipe":
				act["target"] = map[string]any{"point": params["from"]}
				action["to"] = map[string]any{"point": params["to"]}
				if duration, ok := params["durationMs"]; ok {
					action["durationMs"] = duration
				}
			}
			_, runErr = s.Authority.Input(guarded, ws, record.HoldID, "", request.OperationID, "act", act, "")
		}
	}
	op.Done = true
	if runErr != nil && (op.SDK == nil || op.SDK.Settlement != "unknown") {
		op.ErrorCode = "RECORDING_EXECUTION_FAILED"
	}
	// The native ledger already owns the effect. Record its result even when
	// the caller went away; this does not dispatch or retry a device command.
	finishCtx := context.Background()
	current, currentRevision, readErr := s.read(finishCtx, ws, principal, record.RecordingID)
	if readErr != nil {
		return contracts.RecordingInputResult{Recording: record.RecordingSession}, errors.Join(runErr, readErr)
	}
	opRevision, readErr := s.Store.GetInWorkspace(finishCtx, "recording_operation", request.OperationID, ws, &old)
	if readErr != nil {
		return contracts.RecordingInputResult{}, errors.Join(runErr, readErr)
	}
	// Persist completion before deriving the public source; both publications
	// have FULL barriers and the pending identity remains queryable on failure.
	if err = s.Store.Batch(finishCtx, []store.Doc{{Kind: "recording_operation", ID: request.OperationID, Workspace: ws, Expected: &opRevision, Value: op}}, "recording.operation_settled", record.RecordingID, nil); err != nil {
		return contracts.RecordingInputResult{Recording: current.RecordingSession}, errors.Join(runErr, err)
	}
	current, input, assertion, sdk, err := s.derive(finishCtx, current)
	if err == nil {
		err = s.Store.Batch(finishCtx, []store.Doc{{Kind: "recording_session", ID: current.RecordingID, Workspace: ws, Expected: &currentRevision, Value: current}}, "recording.updated", record.RecordingID, nil)
	}
	if input == nil && err == nil {
		input, readErr = s.original(finishCtx, current, request.OperationID)
		err = errors.Join(err, readErr)
	}
	return response(current, input, assertion, sdk), err
}
func (s *Service) Stop(ctx context.Context, ws, principal, id string) (contracts.RecordingSession, error) {
	record, revision, err := s.read(ctx, ws, principal, id)
	if err != nil {
		return record.RecordingSession, err
	}
	if record.Publishing {
		return record.RecordingSession, nil
	}
	record, err = s.currentSession(ctx, record)
	if err != nil {
		return record.RecordingSession, err
	}
	record.StopRequested = true
	record.State = "stopping"
	if err = s.Store.Batch(ctx, []store.Doc{{Kind: "recording_session", ID: id, Workspace: ws, Expected: &revision, Value: record}}, "recording.stopping", id, nil); err != nil {
		return record.RecordingSession, err
	}
	revision++
	record, _, _, _, err = s.derive(ctx, record)
	if err != nil {
		return record.RecordingSession, err
	}
	if record.PendingOperationID != "" {
		err = s.Store.Batch(ctx, []store.Doc{{Kind: "recording_session", ID: id, Workspace: ws, Expected: &revision, Value: record}}, "recording.incomplete", id, nil)
		return record.RecordingSession, err
	}
	record.Publishing = true
	record.State = "incomplete"
	// Before crossing into the ordinary draft writer, keep an explicit durable
	// unresolved publication marker. A crash cannot create a second draft.
	record.ErrorCode = "RECORDING_DRAFT_UNCONFIRMED"
	if err = s.Store.Batch(ctx, []store.Doc{{Kind: "recording_session", ID: id, Workspace: ws, Expected: &revision, Value: record}}, "recording.publishing", id, nil); err != nil {
		return record.RecordingSession, err
	}
	revision++
	draft, saveErr := s.SaveDraft(ctx, ws, "", record.Title, record.Source, "typescript", map[string]any{}, nil)
	if saveErr != nil {
		record.State = "incomplete"
		return record.RecordingSession, saveErr
	}
	data, _ := json.Marshal(draft)
	var saved contracts.CaseDraft
	if err = contracts.DecodeJSON(data, &saved); err != nil {
		return record.RecordingSession, err
	}
	record.Draft = contracts.CaseDraftBase{CaseID: saved.CaseID, Revision: saved.Revision}
	record.ErrorCode = record.Failure
	if record.Failure == "" {
		record.State = "stopped"
	}
	docs := []store.Doc{{Kind: "recording_session", ID: id, Workspace: ws, Expected: &revision, Value: record}}
	if record.PendingOperationID == "" {
		var lock map[string]string
		if lr, e := s.Store.GetInWorkspace(ctx, "recording_hold", record.HoldID, ws, &lock); e == nil && lock["recordingId"] == id {
			docs = append(docs, store.Doc{Kind: "recording_hold", ID: record.HoldID, Workspace: ws, Expected: &lr, Delete: true})
		}
	}
	err = s.Store.Batch(ctx, docs, "recording.stopped", id, nil)
	return record.RecordingSession, err
}

func response(record session, input *contracts.NativeInput, assertion *contracts.NativeWaitResult, sdk *contracts.AppSDKCallResult) contracts.RecordingInputResult {
	result := contracts.RecordingInputResult{Recording: record.RecordingSession}
	if input != nil {
		result.Input = *input
	}
	if assertion != nil {
		result.Assertion = *assertion
	}
	if sdk != nil {
		result.Sdk = *sdk
	}
	return result
}

func (s *Service) sdkCall(ctx context.Context, ws string, record session, inputID string, params map[string]any) (appsdk.CallResult, error) {
	if s.SDK == nil {
		return appsdk.CallResult{}, errors.New("APP_SDK_UNAVAILABLE")
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return appsdk.CallResult{}, err
	}
	var request contracts.AppSDKCallParams
	if err = contracts.DecodeJSON(raw, &request); err != nil {
		return appsdk.CallResult{}, err
	}
	return s.SDK.Call(ctx, ws, record.HoldID, "", inputID, request.App, appsdk.CallRequest{PluginID: request.PluginID, PluginVersion: request.PluginVersion, BridgeID: request.BridgeID, Tool: request.Tool, Params: request.Params, ExpectedSDKDeviceID: request.ExpectedSDKDeviceID})
}
