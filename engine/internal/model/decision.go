package model

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"time"

	"dev.vilox/engine/internal/executiontrace"
)

const decisionTimeout = 60 * time.Second

// Decision questions select from an authored finite domain. They never carry
// generated native commands or executable code.
type Choice struct {
	Value       string `json:"value"`
	Description string `json:"description"`
}
type Level struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}
type Question struct {
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	Instructions string   `json:"instructions"`
	Choices      []Choice `json:"choices,omitempty"`
	Levels       []Level  `json:"levels,omitempty"`
}
type DecisionImage struct {
	Reference string
	PNGBase64 string
}
type DecisionRequest struct {
	ObservationID string
	State         any
	Images        []DecisionImage
	Questions     []Question
}
type Probability struct {
	Value       string  `json:"value"`
	Probability float64 `json:"probability"`
}
type Answer struct {
	Name          string        `json:"name"`
	Type          string        `json:"type"`
	Choice        string        `json:"choice,omitempty"`
	Probability   *float64      `json:"probability,omitempty"`
	Score         *float64      `json:"score,omitempty"`
	Confidence    *float64      `json:"confidence,omitempty"`
	Probabilities []Probability `json:"probabilities,omitempty"`
}
type DecisionResult struct {
	ObservationID            string   `json:"observationId,omitempty"`
	Provider                 string   `json:"provider"`
	Protocol                 string   `json:"protocol"`
	RequestedReasoningEffort string   `json:"requestedReasoningEffort,omitempty"`
	Model                    string   `json:"model"`
	Answers                  []Answer `json:"answers"`
	DurationMs               int64    `json:"durationMs"`
}

func (g *Gateway) Decide(ctx context.Context, workspace, owner string, c Config, session *Session, input DecisionRequest) (DecisionResult, error) {
	defer executiontrace.Stage(ctx, "model.decision")()
	if c.WorkspaceID != workspace {
		return DecisionResult{}, errors.New("MODEL_CONFIG_WORKSPACE_MISMATCH")
	}
	if !supports(c.Protocol, DecideCapability) {
		return DecisionResult{}, errors.New("MODEL_DECISION_PROTOCOL_REQUIRED")
	}
	body, err := decisionBody(c, input)
	if err != nil {
		return DecisionResult{}, err
	}
	if session == nil {
		return DecisionResult{}, errors.New("MODEL_SESSION_REQUIRED")
	}
	if trace := executiontrace.TraceID(ctx); trace != "" {
		// The diagnostic uses the same state and questions as the wire compiler.
		// Image references retain the exact evidence without logging pixel blobs
		// or provider credentials. Normal runs do not serialize this payload.
		refs := make([]string, len(input.Images))
		for index, image := range input.Images {
			refs[index] = image.Reference
		}
		payload, _ := json.Marshal(map[string]any{"state": input.State, "questions": input.Questions, "imageReferences": refs})
		slog.InfoContext(ctx, "model_decision_request", "traceId", trace, "workspaceId", workspace, "ownerId", owner,
			"observationId", input.ObservationID, "provider", c.Protocol, "model", c.Model, "payload", string(payload))
	}
	started := session.beginCall()
	defer func() { session.recordDuration(time.Since(started)) }()
	if err := g.Store.Append(ctx, workspace, "model.decision_started", owner, map[string]any{
		"observationId": input.ObservationID,
		"provider":      c.Protocol,
		"model":         c.Model,
	}); err != nil {
		return DecisionResult{}, err
	}
	decisionContext, cancel := context.WithTimeout(ctx, decisionTimeout)
	defer cancel()
	data, err := g.postJSON(decisionContext, c, body, 16<<20)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return DecisionResult{}, errors.New("MODEL_DECISION_TIMEOUT")
		}
		return DecisionResult{}, err
	}
	var result DecisionResult
	if c.Protocol == "openai-responses" {
		result, err = decodeResponsesDecision(c, input, data)
	} else {
		result, err = decodeDecision(c, input, data)
	}
	if err != nil {
		return DecisionResult{}, err
	}
	result.Protocol, result.DurationMs = c.Protocol, time.Since(started).Milliseconds()
	result.RequestedReasoningEffort = c.ReasoningEffort
	if err := g.Store.Append(ctx, workspace, "model.decision", owner, result); err != nil {
		return DecisionResult{}, err
	}
	return result, nil
}

func decisionBody(c Config, request DecisionRequest) (map[string]any, error) {
	if len(request.Questions) == 0 || len(request.Questions) > 400 {
		return nil, errors.New("MODEL_DECISION_QUESTIONS_INVALID")
	}
	seen := make(map[string]bool)
	for _, question := range request.Questions {
		if question.Name == "" || seen[question.Name] || question.Instructions == "" {
			return nil, errors.New("MODEL_DECISION_QUESTION_INVALID")
		}
		seen[question.Name] = true
		switch question.Type {
		case "predicate":
			if len(question.Choices)+len(question.Levels) != 0 {
				return nil, errors.New("MODEL_DECISION_QUESTION_INVALID")
			}
		case "choice":
			if len(question.Choices) < 2 || len(question.Choices) > 255 || len(question.Levels) != 0 {
				return nil, errors.New("MODEL_DECISION_CHOICES_INVALID")
			}
			values := make(map[string]bool)
			for _, option := range question.Choices {
				if option.Value == "" || values[option.Value] {
					return nil, errors.New("MODEL_DECISION_CHOICES_INVALID")
				}
				values[option.Value] = true
			}
		case "score":
			if len(question.Levels) < 2 || len(question.Levels) > 10 || len(question.Choices) != 0 {
				return nil, errors.New("MODEL_DECISION_LEVELS_INVALID")
			}
			for _, level := range question.Levels {
				if level.Label == "" {
					return nil, errors.New("MODEL_DECISION_LEVELS_INVALID")
				}
			}
		default:
			return nil, errors.New("MODEL_DECISION_QUESTION_UNSUPPORTED")
		}
	}
	state, err := json.Marshal(request.State)
	if err != nil {
		return nil, err
	}
	if c.Protocol == "openai-responses" {
		return responsesDecisionBody(c, request)
	}
	if c.Protocol == "openai-decisions" {
		parts := []any{map[string]any{"type": "input_text", "text": string(state)}}
		for _, image := range request.Images {
			if image.Reference == "" || image.PNGBase64 == "" {
				return nil, errors.New("MODEL_DECISION_IMAGE_INVALID")
			}
			parts = append(parts, map[string]any{"type": "input_text", "text": "Image reference: " + image.Reference},
				map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + image.PNGBase64})
		}
		return map[string]any{"model": c.Model, "input": []any{map[string]any{"role": "user", "content": parts}}, "questions": request.Questions}, nil
	}
	questions := make(map[string]any)
	for _, question := range request.Questions {
		wire := map[string]any{"type": question.Type, "instructions": question.Instructions}
		switch question.Type {
		case "predicate":
			wire["type"] = "noul"
		case "choice":
			criteria := make(map[string]string)
			for _, choice := range question.Choices {
				criteria[choice.Value] = choice.Description
			}
			wire["criteria"] = criteria
		case "score":
			criteria := make([]string, 0, len(question.Levels))
			for _, level := range question.Levels {
				criteria = append(criteria, level.Label+": "+level.Description)
			}
			wire["criteria"] = criteria
		}
		questions[question.Name] = wire
	}
	body := map[string]any{"model": c.Model, "state": request.State, "questions": questions}
	if len(request.Images) > 0 {
		if !c.ExperimentalImages {
			return nil, errors.New("MODEL_EXPERIMENTAL_IMAGES_DISABLED")
		}
		assets := make(map[string]any)
		for _, image := range request.Images {
			if image.Reference == "" || image.PNGBase64 == "" || assets[image.Reference] != nil {
				return nil, errors.New("MODEL_DECISION_IMAGE_INVALID")
			}
			assets[image.Reference] = map[string]any{"type": "image", "format": "png", "data_base64": image.PNGBase64}
		}
		body["assets"] = assets
	}
	return body, nil
}

type decisionWireAnswer struct {
	Name          string          `json:"name"`
	Type          string          `json:"type"`
	Choice        string          `json:"choice"`
	Probability   *float64        `json:"probability"`
	Noul          *float64        `json:"noul"`
	Score         *float64        `json:"score"`
	Confidence    *float64        `json:"confidence"`
	Probabilities json.RawMessage `json:"probabilities"`
}

func decodeDecision(c Config, request DecisionRequest, data []byte) (DecisionResult, error) {
	invalid := errors.New("MODEL_DECISION_RESPONSE_INVALID")
	var wire struct {
		Model   string          `json:"model"`
		Answers json.RawMessage `json:"answers"`
	}
	if json.Unmarshal(data, &wire) != nil || wire.Model == "" {
		return DecisionResult{}, invalid
	}
	answers := make(map[string]decisionWireAnswer)
	if c.Protocol == "openai-decisions" {
		var list []decisionWireAnswer
		if json.Unmarshal(wire.Answers, &list) != nil || len(list) != len(request.Questions) {
			return DecisionResult{}, invalid
		}
		for _, answer := range list {
			if answer.Name == "" || answers[answer.Name].Type != "" {
				return DecisionResult{}, invalid
			}
			answers[answer.Name] = answer
		}
	} else if json.Unmarshal(wire.Answers, &answers) != nil {
		return DecisionResult{}, invalid
	}
	if len(answers) != len(request.Questions) {
		return DecisionResult{}, invalid
	}
	result := DecisionResult{ObservationID: request.ObservationID, Provider: c.Provider, Model: wire.Model, Answers: make([]Answer, 0, len(answers))}
	for _, question := range request.Questions {
		wireAnswer, present := answers[question.Name]
		if !present {
			return DecisionResult{}, invalid
		}
		answer := Answer{Name: question.Name, Type: question.Type, Confidence: wireAnswer.Confidence}
		if wireAnswer.Type == "refusal" && c.Protocol == "openai-decisions" {
			answer.Type = "refusal"
			result.Answers = append(result.Answers, answer)
			continue
		}
		expectedType := question.Type
		if c.Protocol == "typesafe-systemone" && expectedType == "predicate" {
			expectedType = "noul"
		}
		if wireAnswer.Type != expectedType {
			return DecisionResult{}, invalid
		}
		if question.Type == "predicate" {
			answer.Probability = wireAnswer.Probability
			if c.Protocol == "typesafe-systemone" {
				answer.Probability = wireAnswer.Noul
			}
			if !probability(answer.Probability) {
				return DecisionResult{}, invalid
			}
		} else {
			if !probability(answer.Confidence) {
				return DecisionResult{}, invalid
			}
			distribution := make(map[string]float64)
			if c.Protocol == "typesafe-systemone" {
				if json.Unmarshal(wireAnswer.Probabilities, &distribution) != nil {
					return DecisionResult{}, invalid
				}
			} else {
				var values []struct {
					Value       json.RawMessage `json:"value"`
					Probability *float64        `json:"probability"`
				}
				if json.Unmarshal(wireAnswer.Probabilities, &values) != nil {
					return DecisionResult{}, invalid
				}
				for _, value := range values {
					var key string
					if question.Type == "choice" {
						if json.Unmarshal(value.Value, &key) != nil {
							return DecisionResult{}, invalid
						}
					} else {
						var index int
						if json.Unmarshal(value.Value, &index) != nil {
							return DecisionResult{}, invalid
						}
						key = strconv.Itoa(index)
					}
					if _, duplicate := distribution[key]; duplicate || !probability(value.Probability) {
						return DecisionResult{}, invalid
					}
					distribution[key] = *value.Probability
				}
			}
			keys := make([]string, 0)
			if question.Type == "choice" {
				answer.Choice = wireAnswer.Choice
				for _, option := range question.Choices {
					keys = append(keys, option.Value)
				}
				if _, found := distribution[answer.Choice]; !found {
					return DecisionResult{}, invalid
				}
			} else {
				answer.Score = wireAnswer.Score
				if answer.Score == nil || math.IsNaN(*answer.Score) || math.IsInf(*answer.Score, 0) || *answer.Score < 0 || *answer.Score > float64(len(question.Levels)-1) {
					return DecisionResult{}, invalid
				}
				for index := range question.Levels {
					keys = append(keys, strconv.Itoa(index))
				}
			}
			if len(keys) != len(distribution) {
				return DecisionResult{}, invalid
			}
			sum := 0.0
			for _, key := range keys {
				p, present := distribution[key]
				if !present || !probability(&p) {
					return DecisionResult{}, invalid
				}
				sum += p
				answer.Probabilities = append(answer.Probabilities, Probability{key, p})
			}
			// TypeSafe reports rounded probabilities whose sum is approximate.
			// Preserve its statistics and selected choice without renormalizing.
			if c.Protocol == "openai-decisions" && math.Abs(sum-1) > 0.0001 {
				return DecisionResult{}, invalid
			}
		}
		result.Answers = append(result.Answers, answer)
	}
	return result, nil
}

func probability(value *float64) bool {
	return value != nil && !math.IsNaN(*value) && !math.IsInf(*value, 0) && *value >= 0 && *value <= 1
}
