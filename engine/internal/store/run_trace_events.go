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
CREATE INDEX IF NOT EXISTS docs_trace_hold ON docs(workspace,json_extract(body,'$.ownerId'),id) WHERE kind='hold' AND json_extract(body,'$.ownerKind')='run';
CREATE INDEX IF NOT EXISTS docs_trace_binding ON docs(workspace,json_extract(body,'$.ownerId'),id) WHERE kind='binding' AND json_extract(body,'$.ownerScope')='run';
CREATE INDEX IF NOT EXISTS docs_trace_native_operation ON docs(workspace,json_extract(body,'$.holdId'),id) WHERE kind='native_operation';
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
 SELECT id,body FROM docs INDEXED BY docs_trace_hold
 WHERE kind='hold' AND workspace=?1 AND json_extract(body,'$.ownerKind')='run'
 AND json_extract(body,'$.ownerId')=?2 AND json_extract(body,'$.holdId')=id
 AND json_extract(body,'$.workspaceId')=?1
 AND (?3='' OR id IN (SELECT json_extract(body,'$.holdId') FROM attempts))
),
inputs AS MATERIALIZED (
 SELECT i.id,i.body FROM docs i INDEXED BY docs_input_trace
 WHERE i.kind='input' AND i.workspace=?1 AND json_extract(i.body,'$.ownerId')=?2
 AND json_extract(i.body,'$.inputId')=i.id
 AND (?3='' OR json_extract(i.body,'$.attemptId')=?3)
 AND (COALESCE(json_extract(i.body,'$.attemptId'),'')='' OR EXISTS (
  SELECT 1 FROM attempts a WHERE a.id=json_extract(i.body,'$.attemptId')
  AND json_extract(a.body,'$.deviceId')=json_extract(i.body,'$.deviceId')
  AND (COALESCE(json_extract(i.body,'$.holdId'),'')='' OR json_extract(a.body,'$.holdId')=json_extract(i.body,'$.holdId'))))
 AND (COALESCE(json_extract(i.body,'$.holdId'),'')='' OR EXISTS (
  SELECT 1 FROM holds h WHERE h.id=json_extract(i.body,'$.holdId')
  AND json_extract(h.body,'$.deviceId')=json_extract(i.body,'$.deviceId')))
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
 SELECT c.id,'closure' FROM docs c INDEXED BY docs_closure_owner
 WHERE c.kind='closure' AND c.workspace=?1
 AND json_extract(c.body,'$.ownerId') IN (SELECT id FROM attempts)
 AND json_extract(c.body,'$.ownerScope')='attempt' AND json_extract(c.body,'$.resourceId')=c.id
 UNION ALL
 SELECT c.id,'closure' FROM docs c INDEXED BY docs_closure_owner
 WHERE c.kind='closure' AND c.workspace=?1 AND json_extract(c.body,'$.ownerId')=?2
 AND json_extract(c.body,'$.ownerScope')='run' AND json_extract(c.body,'$.resourceId')=c.id AND ?3=''
 UNION ALL
 SELECT n.id,'native' FROM holds h
 JOIN docs n INDEXED BY docs_trace_native_operation
 ON n.kind='native_operation' AND n.workspace=?1 AND json_extract(n.body,'$.holdId')=h.id
 WHERE json_extract(n.body,'$.operationId')=n.id AND json_extract(n.body,'$.workspaceId')=?1
 AND json_extract(n.body,'$.deviceId')=json_extract(h.body,'$.deviceId')
 AND (?3='' OR json_extract(n.body,'$.attemptId')=?3)
 AND (COALESCE(json_extract(n.body,'$.attemptId'),'')='' OR EXISTS (
  SELECT 1 FROM attempts a WHERE a.id=json_extract(n.body,'$.attemptId')
  AND json_extract(a.body,'$.holdId')=h.id AND json_extract(a.body,'$.deviceId')=json_extract(n.body,'$.deviceId')))
 UNION ALL
 SELECT s.id,'sdk' FROM holds h
 JOIN docs s INDEXED BY docs_trace_sdk_session
 ON s.kind='app_sdk_session' AND s.workspace=?1 AND json_extract(s.body,'$.holdId')=h.id
 WHERE json_extract(s.body,'$.sessionId')=s.id AND json_extract(s.body,'$.workspaceId')=?1
 AND json_extract(s.body,'$.deviceId')=json_extract(h.body,'$.deviceId')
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
	rows, err := s.reader(ctx).QueryContext(ctx, runTraceEventsSQL, workspace, run, attempt, low, high, limit+1)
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
