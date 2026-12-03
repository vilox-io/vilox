package bilibili

import (
	"encoding/json"

	"dev.vilox/engine/internal/contracts"
)

// FlowDecodeInput is materialized by an authorized caller. Payload keys are
// evidence IDs from this exact Flow; this command reads their materialized bytes.
type FlowDecodeInput struct {
	Context             *DescriptorBundle `json:"context,omitempty"`
	Flow                contracts.Flow    `json:"flow"`
	Payloads            map[string][]byte `json:"payloads"`
	DescriptorBase64    []byte            `json:"descriptorBase64,omitempty"`
	RequestMessageType  string            `json:"requestMessageType,omitempty"`
	ResponseMessageType string            `json:"responseMessageType,omitempty"`
	NeuronQuery         *NeuronQuery      `json:"neuronQuery,omitempty"`
}

type DetailError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type FlowSection struct {
	ID          string          `json:"id"`
	Kind        string          `json:"kind"`
	Title       string          `json:"title"`
	Status      string          `json:"status"`
	EvidenceIDs []string        `json:"evidenceIds,omitempty"`
	Data        json.RawMessage `json:"data,omitempty"`
	Error       *DetailError    `json:"error,omitempty"`
}

type FlowDetails struct {
	SchemaVersion int           `json:"schemaVersion"`
	FlowID        string        `json:"flowId"`
	Status        string        `json:"status"`
	Sections      []FlowSection `json:"sections"`
}
