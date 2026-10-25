package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"encoding/json"
	"errors"
	"time"
)

func queryProjection(params map[string]any) contracts.ObservationProjection {
	return contracts.ObservationProjection(getString(params, "projection"))
}
func queryCapability(projection contracts.ObservationProjection) string {
	if contracts.ObservationHasPixels(projection) {
		return model.VisionCapability
	}
	return model.GenerateCapability
}

func (o *Orchestrator) agentQuery(ctx context.Context, workspace string, a contracts.Attempt, params map[string]any) (any, error) {
	if o.Model == nil {
		return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	instruction := getString(params, "instruction")
	if instruction == "" {
		return nil, errors.New("AGENT_QUERY_INSTRUCTION_REQUIRED")
	}
	schema := object(params, "schema")
	if len(schema) == 0 {
		return nil, errors.New("AGENT_QUERY_SCHEMA_REQUIRED")
	}
	config, session, err := o.agentModelCapability(ctx, workspace, a.AttemptID, queryCapability(queryProjection(params)))
	if err != nil {
		return nil, err
	}
	_, refs, err := o.perceptionObservation(ctx, workspace, a, queryProjection(params), getString(params, "observationId"))
	if err != nil {
		return nil, err
	}
	schemaBytes, _ := json.Marshal(schema)
	goal := instruction + "\nReturn value matching this JSON schema: " + string(schemaBytes)
	decision, err := o.Model.Generate(ctx, workspace, a.AttemptID, config, session, "AgentQuery", refs, goal)
	if err != nil {
		return nil, err
	}
	if err := validateAgentEvidenceRefs(decision, refs); err != nil {
		return nil, err
	}
	value, ok := decision["value"]
	if !ok {
		return nil, errors.New("MODEL_QUERY_VALUE_MISSING")
	}
	if err := contracts.ValidateJSONSchema(schema, value); err != nil {
		return nil, errors.New("AGENT_QUERY_SCHEMA_MISMATCH")
	}
	return value, nil
}

func (o *Orchestrator) agentWatch(ctx context.Context, workspace string, a contracts.Attempt, params map[string]any) (any, error) {
	if o.Model == nil {
		return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	instruction := getString(params, "instruction")
	if instruction == "" {
		return nil, errors.New("AGENT_WATCH_INSTRUCTION_REQUIRED")
	}
	schema := object(params, "schema")
	if len(schema) == 0 {
		return nil, errors.New("AGENT_WATCH_SCHEMA_REQUIRED")
	}
	duration := durationParam(params, 2500)
	if raw, ok := numericValue(params["durationMs"]); ok {
		duration = durationParam(map[string]any{"timeoutMs": raw}, 2500)
	}
	interval := durationParam(params, 500)
	if raw, ok := numericValue(params["intervalMs"]); ok {
		interval = durationParam(map[string]any{"timeoutMs": raw}, 500)
	}
	maxFrames := 6
	if raw, ok := numericValue(params["maxFrames"]); ok && raw >= 1 && raw <= 64 {
		maxFrames = int(raw)
	}
	watchCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	frames := []map[string]any{}
	result := func(status string) (any, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(frames) < 2 {
			status = "incomplete"
		}
		return map[string]any{"frames": frames, "status": status}, nil
	}
	interrupted := func(err error) (any, error) {
		if watchCtx.Err() != nil && ctx.Err() == nil {
			return result("incomplete")
		}
		return nil, err
	}
	config, session, err := o.agentModelCapability(watchCtx, workspace, a.AttemptID, queryCapability(queryProjection(params)))
	if err != nil {
		return nil, err
	}
	schemaBytes, _ := json.Marshal(schema)
	for len(frames) < maxFrames {
		if watchCtx.Err() != nil {
			return result("complete")
		}
		observation, refs, err := o.perceptionObservation(watchCtx, workspace, a, queryProjection(params), "")
		if err != nil {
			return interrupted(err)
		}
		goal := instruction + "\nReturn value matching this JSON schema: " + string(schemaBytes)
		decision, err := o.Model.Generate(watchCtx, workspace, a.AttemptID, config, session, "AgentQuery", refs, goal)
		if err != nil {
			return interrupted(err)
		}
		if watchCtx.Err() != nil {
			return result("incomplete")
		}
		if err := validateAgentEvidenceRefs(decision, refs); err != nil {
			return nil, err
		}
		value := decision["value"]
		if err := contracts.ValidateJSONSchema(schema, value); err != nil {
			return nil, errors.New("AGENT_WATCH_SCHEMA_MISMATCH")
		}
		frames = append(frames, map[string]any{"observation": observation, "value": value, "publicExplanation": decision["publicExplanation"], "evidenceRefs": decision["evidenceRefs"]})
		if len(frames) >= maxFrames {
			return result("incomplete")
		}
		timer := time.NewTimer(interval)
		select {
		case <-watchCtx.Done():
			timer.Stop()
			return result("complete")
		case <-timer.C:
		}
	}
	return result("incomplete")
}
