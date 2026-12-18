package model

import (
	"encoding/json"
	"errors"
	"strings"
)

// Responses uses its own wire format at the explicitly configured endpoint.
// It shares the caller's session and transport with the other protocols.
func openAIResponsesBody(model, system, prompt string, images []string) map[string]any {
	parts := []any{map[string]any{"type": "input_text", "text": prompt}}
	for _, image := range images {
		parts = append(parts, map[string]any{"type": "input_image", "image_url": imageDataURL(image)})
	}
	return map[string]any{
		"model": model,
		// JSON mode validates the input messages, so the instruction belongs
		// in a developer message rather than only the instructions shortcut.
		"input": []any{
			map[string]any{"role": "developer", "content": []any{map[string]any{"type": "input_text", "text": system}}},
			map[string]any{"role": "user", "content": parts},
		},
		"store": false, "text": map[string]any{"format": map[string]any{"type": "json_object"}},
	}
}

func openAIResponsesTokenUsage(raw json.RawMessage) tokenUsage {
	return parseTokenUsage(raw, "input_tokens", "output_tokens")
}

type openAIResponse struct {
	Status            string          `json:"status"`
	Error             json.RawMessage `json:"error"`
	IncompleteDetails json.RawMessage `json:"incomplete_details"`
	Output            []struct {
		Type    string  `json:"type"`
		Role    string  `json:"role"`
		Status  string  `json:"status"`
		Phase   *string `json:"phase"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
}

func (response openAIResponse) text() (string, error) {
	if response.Status != "completed" {
		return "", errors.New("MODEL_RESPONSE_INCOMPLETE")
	}
	if len(response.Error) != 0 && string(response.Error) != "null" || len(response.IncompleteDetails) != 0 && string(response.IncompleteDetails) != "null" {
		return "", errors.New("MODEL_RESPONSE_INVALID")
	}
	// Phased Responses separate commentary from final_answer. Once a phase
	// appears, only final_answer text is returned.
	var legacyText, finalText strings.Builder
	hasExplicitPhase := false
	hasFinalAnswer := false
	for _, item := range response.Output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || item.Role != "assistant" || item.Status != "completed" {
			return "", errors.New("MODEL_RESPONSE_INVALID")
		}
		phase := ""
		if item.Phase != nil {
			phase = *item.Phase
			switch phase {
			case "commentary":
				hasExplicitPhase = true
			case "final_answer":
				hasExplicitPhase = true
				hasFinalAnswer = true
			default:
				return "", errors.New("MODEL_RESPONSE_INVALID")
			}
		}
		for _, part := range item.Content {
			if part.Type == "refusal" {
				return "", errors.New("MODEL_RESPONSE_REFUSED")
			}
			if part.Type != "output_text" {
				return "", errors.New("MODEL_RESPONSE_INVALID")
			}
			switch phase {
			case "commentary":
			case "final_answer":
				finalText.WriteString(part.Text)
			default:
				legacyText.WriteString(part.Text)
			}
		}
	}
	if hasExplicitPhase {
		if !hasFinalAnswer {
			return "", errors.New("MODEL_RESPONSE_NONFINAL")
		}
		return finalText.String(), nil
	}
	return legacyText.String(), nil
}
