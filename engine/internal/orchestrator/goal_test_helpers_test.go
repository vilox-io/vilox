package orchestrator

import (
	"dev.vilox/engine/internal/model"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

type goalWireQuestion struct {
	Name         string         `json:"name"`
	Instructions string         `json:"instructions"`
	Choices      []model.Choice `json:"choices"`
}
type goalWireRequest struct {
	Input     json.RawMessage    `json:"input"`
	Questions []goalWireQuestion `json:"questions"`
}

func readGoalDecision(t *testing.T, r *http.Request) goalWireRequest {
	t.Helper()
	var body goalWireRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Error(err)
	}
	if len(body.Questions) != 1 {
		t.Error("goal did not use one finite choice", len(body.Questions))
	}
	return body
}
func writeGoalDecision(t *testing.T, w http.ResponseWriter, body goalWireRequest, prefix string) {
	t.Helper()
	if len(body.Questions) != 1 {
		w.WriteHeader(500)
		return
	}
	q := body.Questions[0]
	selected := ""
	for _, choice := range q.Choices {
		if strings.HasPrefix(choice.Description, prefix) {
			selected = choice.Value
			break
		}
	}
	if selected == "" {
		t.Errorf("choice %q absent from %+v", prefix, q.Choices)
		w.WriteHeader(500)
		return
	}
	distribution := []map[string]any{}
	for _, choice := range q.Choices {
		p := 0.0
		if choice.Value == selected {
			p = 1
		}
		distribution = append(distribution, map[string]any{"value": choice.Value, "probability": p})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"model": "controlled-decider", "answers": []any{map[string]any{"name": q.Name, "type": "choice", "choice": selected, "confidence": 1, "probabilities": distribution}}})
}
