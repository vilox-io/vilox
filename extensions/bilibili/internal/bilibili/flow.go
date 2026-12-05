package bilibili

import (
	"encoding/json"
)

// Flow is the flow-decode input supplied by the Engine. Bodies are addressed
// through the payload map so the decoder reads exact evidence bytes.
type Flow struct {
	FlowID                   string            `json:"flowId"`
	DeviceID                 string            `json:"deviceId,omitempty"`
	Method                   string            `json:"method"`
	URL                      string            `json:"url"`
	Status                   int64             `json:"status,omitempty"`
	RuleID                   string            `json:"ruleId,omitempty"`
	SourceLevel              string            `json:"sourceLevel,omitempty"`
	RequestHeaders           map[string]string `json:"requestHeaders,omitempty"`
	ResponseHeaders          map[string]string `json:"responseHeaders,omitempty"`
	RequestTrailers          map[string]string `json:"requestTrailers,omitempty"`
	ResponseTrailers         map[string]string `json:"responseTrailers,omitempty"`
	RequestBodyRef           string            `json:"requestBodyRef,omitempty"`
	ResponseBodyRef          string            `json:"responseBodyRef,omitempty"`
	ForwardedRequestBodyRef  string            `json:"forwardedRequestBodyRef,omitempty"`
	DeliveredResponseBodyRef string            `json:"deliveredResponseBodyRef,omitempty"`
	RequestDecodedBodyRef    string            `json:"requestDecodedBodyRef,omitempty"`
	ResponseDecodedBodyRef   string            `json:"responseDecodedBodyRef,omitempty"`
	RequestHash              string            `json:"requestHash,omitempty"`
	ResponseHash             string            `json:"responseHash,omitempty"`
	RequestSize              string            `json:"requestSize,omitempty"`
	ResponseSize             string            `json:"responseSize,omitempty"`
	RequestContentType       string            `json:"requestContentType,omitempty"`
	ResponseContentType      string            `json:"responseContentType,omitempty"`
	RequestContentEncoding   string            `json:"requestContentEncoding,omitempty"`
	ResponseContentEncoding  string            `json:"responseContentEncoding,omitempty"`
	DurationMs               int64             `json:"durationMs,omitempty"`
	Truncated                bool              `json:"truncated,omitempty"`
	Incomplete               bool              `json:"incomplete,omitempty"`
	Error                    string            `json:"error,omitempty"`
	DecodeError              string            `json:"decodeError,omitempty"`
	At                       string            `json:"at,omitempty"`
	Protocol                 string            `json:"protocol,omitempty"`
	Grpc                     bool              `json:"grpc,omitempty"`
	GrpcStatus               string            `json:"grpcStatus,omitempty"`
	GrpcStatusMessage        string            `json:"grpcStatusMessage,omitempty"`
	RequestComplete          bool              `json:"requestComplete,omitempty"`
	Lifecycle                string            `json:"lifecycle,omitempty"`
}

// FlowDecodeInput is materialized by an authorized caller. Payload keys are
// evidence IDs from this exact Flow; this command reads their materialized bytes.
type FlowDecodeInput struct {
	Context             *DescriptorBundle `json:"context,omitempty"`
	Flow                Flow              `json:"flow"`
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
