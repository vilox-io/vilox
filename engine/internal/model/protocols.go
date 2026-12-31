package model

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
)

const (
	protocolOpenAIResponses   = "openai-responses"
	protocolChatCompletions   = "chat-completions"
	protocolAnthropicMessages = "anthropic-messages"
)

var modelCapabilities = []string{GenerateCapability, DecideCapability, VisionCapability}

type providerRequest struct {
	ctx        context.Context
	gateway    *Gateway
	workspace  string
	config     Config
	credential requestCredential
	format     responseFormat
	system     string
	prompt     string
	images     []string
}

type providerResponse struct {
	model string
	text  string
	usage tokenUsage
}

// protocolAdapter contains only the wire differences used by current callers.
// Every role uses the same gateway loop, cancellation, logging and response
// validation; provider-specific JSON, headers, termination and usage stay in
// the adapter that owns the protocol.
type protocolAdapter struct {
	endpointSuffix   string
	outputTokenLimit bool
	capabilities     []string
	applyHeaders     func(http.Header, requestCredential)
	buildRequest     func(providerRequest) (map[string]any, error)
	decodeResponse   func([]byte) (providerResponse, error)
	adaptOutput      func(string, responseFormat) (string, error)
}

func protocolFor(name string) (protocolAdapter, bool) {
	switch name {
	case protocolOpenAIResponses:
		return openAIResponsesProtocol(), true
	case protocolChatCompletions:
		return chatCompletionsProtocol(), true
	case protocolAnthropicMessages:
		return anthropicMessagesProtocol(), true
	default:
		return protocolAdapter{}, false
	}
}

func (adapter protocolAdapter) supports(capability string) bool {
	return slices.Contains(adapter.capabilities, capability)
}

func supports(protocol, capability string) bool {
	adapter, ok := protocolFor(protocol)
	return ok && adapter.supports(capability)
}

func validCapability(capability string) bool {
	return slices.Contains(modelCapabilities, capability)
}

func validateConnection(c Config) (protocolAdapter, *url.URL, bool, error) {
	adapter, ok := protocolFor(c.Protocol)
	if !ok {
		return protocolAdapter{}, nil, false, errors.New("MODEL_PROTOCOL_UNSUPPORTED")
	}
	if c.OutputTokenLimit != 0 && !adapter.outputTokenLimit {
		return protocolAdapter{}, nil, false, errors.New("MODEL_OUTPUT_TOKEN_LIMIT_UNSUPPORTED")
	}
	if err := validateHeaders(c.Headers); err != nil {
		return protocolAdapter{}, nil, false, err
	}
	endpoint, local, err := validateEndpoint(c)
	if err != nil {
		return protocolAdapter{}, nil, false, err
	}
	return adapter, endpoint, local, nil
}

func validateCapabilityBindings(connections map[string]Config, bindings map[string]string) error {
	for capability, id := range bindings {
		connection, found := connections[id]
		if !validCapability(capability) || !found || !supports(connection.Protocol, capability) {
			return errors.New("MODEL_CAPABILITY_BINDING_INVALID")
		}
	}
	return nil
}

func applyBearerCredential(header http.Header, credential requestCredential) {
	if credential.apiKey != "" {
		header.Set("Authorization", "Bearer "+credential.apiKey)
	}
}
