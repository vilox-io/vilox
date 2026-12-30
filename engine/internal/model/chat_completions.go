package model

import (
	"encoding/json"
	"errors"
)

func chatCompletionsProtocol() protocolAdapter {
	return protocolAdapter{
		endpointSuffix: "/chat/completions",
		capabilities:   modelCapabilities,
		applyHeaders:   applyBearerCredential,
		buildRequest:   buildChatCompletionsRequest,
		decodeResponse: decodeChatCompletionsResponse,
	}
}

func buildChatCompletionsRequest(req providerRequest) (map[string]any, error) {
	body := map[string]any{"model": req.config.Model}
	parts := []any{map[string]any{"type": "text", "text": req.prompt}}
	for _, image := range req.images {
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": imageDataURL(image)}})
	}
	body["messages"] = []any{
		map[string]any{"role": "system", "content": req.system + nativeEncodingSuffix(req.format)},
		map[string]any{"role": "user", "content": parts},
	}
	// Chat Completions keeps its existing response_format wire contract;
	// Responses json_schema syntax is not applied to this protocol.
	body["response_format"] = map[string]any{"type": "json_object"}
	if req.config.ReasoningEffort != "" {
		body["reasoning_effort"] = req.config.ReasoningEffort
	}
	return body, nil
}

func decodeChatCompletionsResponse(data []byte) (providerResponse, error) {
	var wire struct {
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content string  `json:"content"`
				Refusal *string `json:"refusal"`
			} `json:"message"`
		} `json:"choices"`
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return providerResponse{}, errors.New("MODEL_RESPONSE_INVALID")
	}
	response := providerResponse{
		model: wire.Model,
		usage: parseTokenUsage(wire.Usage, "prompt_tokens", "completion_tokens"),
	}
	if len(wire.Choices) != 1 {
		return response, errors.New("MODEL_RESPONSE_INVALID")
	}
	choice := wire.Choices[0]
	response.text = choice.Message.Content
	if choice.FinishReason == "content_filter" || choice.Message.Refusal != nil {
		return response, errors.New("MODEL_RESPONSE_REFUSED")
	}
	if choice.FinishReason != "stop" {
		return response, errors.New("MODEL_RESPONSE_INCOMPLETE")
	}
	return response, nil
}
