package store

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"dev.vilox/engine/internal/contracts"
)

const runTraceIndexSQL = `
CREATE INDEX IF NOT EXISTS docs_trace_attempt ON docs(workspace,json_extract(body,'$.runId'),id) WHERE kind='attempt';
CREATE INDEX IF NOT EXISTS docs_trace_binding ON docs(workspace,json_extract(body,'$.ownerId'),id) WHERE kind='binding' AND json_extract(body,'$.ownerScope')='run';
CREATE INDEX IF NOT EXISTS docs_trace_sdk_session ON docs(workspace,json_extract(body,'$.holdId'),id) WHERE kind='app_sdk_session';
CREATE INDEX IF NOT EXISTS docs_trace_route ON docs(workspace,json_extract(body,'$.runId'),id) WHERE kind='proxy_route';
CREATE INDEX IF NOT EXISTS docs_trace_recording ON docs(workspace,json_extract(body,'$.bindingId'),id) WHERE kind='network_recording';
CREATE INDEX IF NOT EXISTS events_trace_subject ON events(workspace,subject,seq);
CREATE INDEX IF NOT EXISTS events_trace_debug ON events(workspace,json_extract(body,'$.runId'),json_extract(body,'$.attemptId'),seq) WHERE kind IN ('debug.paused','debug.resumed','debug.cancelled');
`

func (s *Store) installRunTrace(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, runTraceIndexSQL)
	return err
}

// Ownership comes from durable identities, never a device/time window. The
// subject seeks touch only this run's documents and its original event rows.
// In particular, a borrowed manual network session is not a run-owned subject.
const runTraceScopeSQL = `WITH
attempts AS MATERIALIZED (
 SELECT id,body FROM docs INDEXED BY docs_trace_attempt
 WHERE kind='attempt' AND workspace=?1 AND json_extract(body,'$.runId')=?2
 AND json_extract(body,'$.attemptId')=id AND (?3='' OR id=?3)
),
holds AS MATERIALIZED (
 SELECT json_extract(value,'$.id') AS id,json_extract(value,'$.deviceId') AS deviceId
 FROM json_each(?8)
),
inputs AS MATERIALIZED (
 SELECT value AS id FROM json_each(?9)
)`

const runTraceEventsSQL = runTraceScopeSQL + `,
bindings AS MATERIALIZED (
 -- Binding admission precedes the attempt's BindingID update. Its own frozen
 -- run/attempt/device identity is already authoritative in that transaction.
 SELECT b.id,b.body FROM docs b INDEXED BY docs_trace_binding
 WHERE b.kind='binding' AND b.workspace=?1 AND json_extract(b.body,'$.ownerScope')='run'
 AND json_extract(b.body,'$.ownerId')=?2 AND json_extract(b.body,'$.bindingId')=b.id
 AND (?3='' OR json_extract(b.body,'$.attemptId')=?3)
 AND (COALESCE(json_extract(b.body,'$.attemptId'),'')='' OR EXISTS (
  SELECT 1 FROM attempts a WHERE a.id=json_extract(b.body,'$.attemptId')
  AND json_extract(a.body,'$.deviceId')=json_extract(b.body,'$.deviceId')))
),
subjects(id,category) AS MATERIALIZED (
 SELECT ?2,'run'
 UNION ALL SELECT id,'attempt' FROM attempts
 UNION ALL SELECT id,'hold' FROM holds
 UNION ALL SELECT id,'input' FROM inputs
 UNION ALL SELECT id,'binding' FROM bindings
 UNION ALL
 SELECT p.id,'endpoint' FROM docs p INDEXED BY docs_endpoint_run
 WHERE p.kind='network_endpoint' AND p.workspace=?1 AND json_extract(p.body,'$.runId')=?2
 AND json_extract(p.body,'$.workspaceId')=?1 AND json_extract(p.body,'$.endpointId')=p.id
 AND EXISTS (SELECT 1 FROM attempts a WHERE a.id=json_extract(p.body,'$.attemptId')
  AND json_extract(a.body,'$.deviceId')=json_extract(p.body,'$.deviceId'))
 UNION ALL
 SELECT p.id,'route' FROM docs p INDEXED BY docs_trace_route
 WHERE p.kind='proxy_route' AND p.workspace=?1 AND json_extract(p.body,'$.runId')=?2
 AND json_extract(p.body,'$.workspaceId')=?1 AND json_extract(p.body,'$.routeId')=p.id
 AND EXISTS (SELECT 1 FROM attempts a WHERE a.id=json_extract(p.body,'$.attemptId')
  AND json_extract(a.body,'$.deviceId')=json_extract(p.body,'$.deviceId'))
 UNION ALL
 SELECT r.id,'recording' FROM bindings b
 JOIN docs r INDEXED BY docs_trace_recording
 ON r.kind='network_recording' AND r.workspace=?1 AND json_extract(r.body,'$.bindingId')=b.id
 WHERE json_extract(r.body,'$.recordingId')=r.id AND json_extract(r.body,'$.attemptId')=json_extract(b.body,'$.attemptId')
 UNION ALL
 SELECT f.id,'flow' FROM bindings b
 JOIN network_index i INDEXED BY network_binding_page
 ON i.kind='flow' AND i.workspace=?1 AND i.binding_id=b.id
 JOIN docs f ON f.kind=i.kind AND f.id=i.id AND f.workspace=i.workspace
 WHERE json_extract(f.body,'$.flowId')=f.id
 AND json_extract(f.body,'$.bindingId')=b.id
 AND json_extract(f.body,'$.sessionId')=json_extract(b.body,'$.sessionId')
 AND (COALESCE(json_extract(f.body,'$.deviceId'),'')='' OR json_extract(f.body,'$.deviceId')=json_extract(b.body,'$.deviceId'))
 UNION ALL
 SELECT json_extract(j.value,'$.id'),'closure' FROM json_each(?7) j
 WHERE (json_extract(j.value,'$.scope')='attempt' AND json_extract(j.value,'$.owner') IN (SELECT id FROM attempts))
 OR (json_extract(j.value,'$.scope')='run' AND json_extract(j.value,'$.owner')=?2 AND ?3='')
 UNION ALL
 SELECT value,'native' FROM json_each(?10)
 UNION ALL
 SELECT s.id,'sdk' FROM holds h
 JOIN docs s INDEXED BY docs_trace_sdk_session
 ON s.kind='app_sdk_session' AND s.workspace=?1 AND json_extract(s.body,'$.holdId')=h.id
 WHERE json_extract(s.body,'$.sessionId')=s.id AND json_extract(s.body,'$.workspaceId')=?1
 AND json_extract(s.body,'$.deviceId')=h.deviceId
 AND (?3='' OR json_extract(s.body,'$.attemptId')=?3)
 AND (COALESCE(json_extract(s.body,'$.attemptId'),'')='' OR EXISTS (
  SELECT 1 FROM attempts a WHERE a.id=json_extract(s.body,'$.attemptId')
  AND json_extract(a.body,'$.holdId')=h.id AND json_extract(a.body,'$.deviceId')=json_extract(s.body,'$.deviceId')))
),
related AS (
 SELECT e.seq FROM subjects s
 JOIN events e INDEXED BY events_trace_subject ON e.workspace=?1 AND e.subject=s.id AND e.seq>?4 AND e.seq<=?5
 -- Gateway subjects are the durable caller owner, never IDs returned inside
 -- a structured model output. Run-wide calls cannot identify one attempt.
 WHERE (e.kind IN ('model.call','model.structured_output','model.decision_started','model.decision','model.text_read')
  AND (s.category='attempt' OR s.category='run' AND ?3=''))
 OR CASE s.category
 WHEN 'run' THEN (e.kind GLOB 'run.*' OR e.kind IN ('app.retirement_planned','execution.sources_recovered','network.client_retirement_planned','network.client_retirement_unresolved'))
  AND (?3='' OR COALESCE(json_extract(e.body,'$.attemptId'),'') IN ('',?3))
 WHEN 'attempt' THEN e.kind GLOB 'attempt.*' OR e.kind GLOB 'worker.context_*'
  OR e.kind IN ('backend.receipt','backend.response_ready','exploration.attempt_sealed','agent.visual_target','model.readonly_review','run.failure_triaged','network.attempt_rules_changed')
  OR e.kind GLOB 'goal.*' OR e.kind GLOB 'ai.selector_*'
 WHEN 'hold' THEN e.kind GLOB 'hold.*'
 WHEN 'input' THEN e.kind GLOB 'input.*'
 WHEN 'binding' THEN e.kind='binding.updated' OR e.kind GLOB 'network.*'
 WHEN 'flow' THEN e.kind='flow.updated' OR e.kind GLOB 'network.*'
 WHEN 'endpoint' THEN e.kind GLOB 'network.endpoint_*' OR e.kind='network_endpoint.updated'
 WHEN 'route' THEN e.kind GLOB 'proxy_route.*' OR e.kind GLOB 'network.route_*'
 WHEN 'recording' THEN e.kind GLOB 'network.recording_*' OR e.kind='network_recording.updated'
 WHEN 'closure' THEN e.kind IN ('closure.updated','backend.planned','execution.resource_retired','worker.start_planned','worker.started','worker.retired','worker.recovered')
 WHEN 'native' THEN e.kind GLOB 'native.operation_*'
 WHEN 'sdk' THEN e.kind GLOB 'app_sdk.*'
 END
 UNION
 SELECT e.seq FROM events e INDEXED BY events_trace_debug
 WHERE e.kind IN ('debug.paused','debug.resumed','debug.cancelled') AND e.workspace=?1
 AND json_extract(e.body,'$.runId')=?2 AND (?3='' OR json_extract(e.body,'$.attemptId')=?3)
 AND json_extract(e.body,'$.attemptId') IN (SELECT id FROM attempts)
 AND json_extract(e.body,'$.checkpointId')=e.subject AND e.seq>?4 AND e.seq<=?5
)
SELECT e.seq,e.workspace,e.kind,e.subject,e.body,e.at FROM related r
JOIN events e ON e.seq=r.seq ORDER BY e.seq LIMIT ?6`

// TraceEventPage preserves persisted event data and timestamps. asOf must be
// obtained in the caller's Store.Snapshot; next belongs only to this timeline.
func (s *Store) TraceEventPage(ctx context.Context, workspace, run, attempt, after, asOf string, limit int) ([]contracts.Event, bool, error) {
	low, err := traceSequence(after)
	if err != nil {
		return nil, false, err
	}
	high, err := traceSequence(asOf)
	if err != nil || low > high || workspace == "" || run == "" || limit < 1 || limit > 100 {
		return nil, false, errors.New("TRACE_CURSOR_INVALID")
	}
	attempts, err := s.runTraceAttempts(ctx, workspace, run, attempt)
	if err != nil {
		return nil, false, err
	}
	holds, err := s.runTraceHolds(workspace, run, attempt, attempts)
	if err != nil {
		return nil, false, err
	}
	inputs, err := s.runTraceInputs(workspace, run, attempt, attempts, holds)
	if err != nil {
		return nil, false, err
	}
	native, err := s.runTraceNativeOperations(workspace, attempt, attempts, holds)
	if err != nil {
		return nil, false, err
	}
	closures, err := s.closureTraceSubjects(workspace)
	if err != nil {
		return nil, false, err
	}
	holdsJSON, err := json.Marshal(holds)
	if err != nil {
		return nil, false, err
	}
	inputIDs := make([]string, 0, len(inputs))
	for _, input := range inputs {
		inputIDs = append(inputIDs, input.InputID)
	}
	inputsJSON, err := json.Marshal(inputIDs)
	if err != nil {
		return nil, false, err
	}
	nativeJSON, err := json.Marshal(native)
	if err != nil {
		return nil, false, err
	}
	rows, err := s.reader(ctx).QueryContext(ctx, runTraceEventsSQL, workspace, run, attempt, low, high, limit+1,
		closures, string(holdsJSON), string(inputsJSON), string(nativeJSON))
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	result := []contracts.Event{}
	for rows.Next() {
		var event contracts.Event
		var sequence int64
		var raw json.RawMessage
		if err := rows.Scan(&sequence, &event.WorkspaceID, &event.Kind, &event.SubjectID, &raw, &event.At); err != nil {
			return nil, false, err
		}
		if len(result) == limit {
			return result, true, nil
		}
		event.Seq = strconv.FormatInt(sequence, 10)
		if err := contracts.DecodeJSON(raw, &event.Data); err != nil {
			return nil, false, err
		}
		result = append(result, event)
	}
	return result, false, rows.Err()
}

type traceHold struct {
	ID       string `json:"id"`
	DeviceID string `json:"deviceId"`
}

func (s *Store) runTraceAttempts(ctx context.Context, workspace, run, attempt string) (map[string]contracts.Attempt, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT id,body FROM docs INDEXED BY docs_trace_attempt
 WHERE kind='attempt' AND workspace=? AND json_extract(body,'$.runId')=?
 AND json_extract(body,'$.attemptId')=id AND (?='' OR id=?)`, workspace, run, attempt, attempt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	attempts := map[string]contracts.Attempt{}
	for rows.Next() {
		var id string
		var raw json.RawMessage
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var value contracts.Attempt
		if err := contracts.DecodeJSON(raw, &value); err != nil {
			return nil, err
		}
		attempts[id] = value
	}
	return attempts, rows.Err()
}

func (s *Store) runTraceHolds(workspace, run, attempt string, attempts map[string]contracts.Attempt) ([]traceHold, error) {
	attemptHolds := map[string]bool{}
	for _, value := range attempts {
		attemptHolds[value.HoldID] = true
	}
	holds := []traceHold{}
	for _, raw := range s.listMemory("hold", workspace, nil) {
		var hold contracts.Hold
		if err := contracts.DecodeJSON(raw, &hold); err != nil {
			return nil, err
		}
		if hold.HoldID == "" || hold.OwnerKind != "run" || hold.OwnerID != run || hold.WorkspaceID != workspace {
			continue
		}
		if attempt != "" && !attemptHolds[hold.HoldID] {
			continue
		}
		holds = append(holds, traceHold{ID: hold.HoldID, DeviceID: hold.DeviceID})
	}
	return holds, nil
}

func (s *Store) runTraceInputs(workspace, run, attempt string, attempts map[string]contracts.Attempt, holds []traceHold) ([]contracts.NativeInput, error) {
	holdDevices := map[string]string{}
	for _, hold := range holds {
		holdDevices[hold.ID] = hold.DeviceID
	}
	inputs := []contracts.NativeInput{}
	for _, raw := range s.listMemory("input", workspace, nil) {
		var input contracts.NativeInput
		if err := contracts.DecodeJSON(raw, &input); err != nil {
			return nil, err
		}
		if input.InputID == "" || input.OwnerID != run || attempt != "" && input.AttemptID != attempt {
			continue
		}
		if input.AttemptID != "" {
			value, ok := attempts[input.AttemptID]
			if !ok || value.DeviceID != input.DeviceID || input.HoldID != "" && value.HoldID != input.HoldID {
				continue
			}
		}
		if input.HoldID != "" && holdDevices[input.HoldID] != input.DeviceID {
			continue
		}
		inputs = append(inputs, input)
	}
	return inputs, nil
}

func (s *Store) runTraceNativeOperations(workspace, attempt string, attempts map[string]contracts.Attempt, holds []traceHold) ([]string, error) {
	holdDevices := map[string]string{}
	for _, hold := range holds {
		holdDevices[hold.ID] = hold.DeviceID
	}
	native := []string{}
	for _, raw := range s.listMemory("native_operation", workspace, nil) {
		var operation contracts.NativeOperationJournal
		if err := contracts.DecodeJSON(raw, &operation); err != nil {
			return nil, err
		}
		device, ok := holdDevices[operation.HoldID]
		if !ok || operation.OperationID == "" || operation.WorkspaceID != workspace ||
			operation.DeviceID != device || attempt != "" && operation.AttemptID != attempt {
			continue
		}
		if operation.AttemptID != "" {
			value, ok := attempts[operation.AttemptID]
			if !ok || value.HoldID != operation.HoldID || value.DeviceID != operation.DeviceID {
				continue
			}
		}
		native = append(native, operation.OperationID)
	}
	return native, nil
}

func traceSequence(value string) (int64, error) {
	if value == "" {
		return 0, nil
	}
	sequence, err := strconv.ParseInt(value, 10, 64)
	if err != nil || sequence < 0 || strconv.FormatInt(sequence, 10) != value {
		return 0, errors.New("TRACE_CURSOR_INVALID")
	}
	return sequence, nil
}
