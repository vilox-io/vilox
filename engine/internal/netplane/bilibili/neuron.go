package bilibili

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

const infocSchemaPath = "infoc/infoc.proto"

//go:embed schemas/infoc/infoc.proto
var infocSchemaSource string

// InfocSchema supplies the business schema to the platform's existing proto
// compiler. The business decoder owns no compiler, registry or network state.
func InfocSchema() (sources map[string]string, roots []string) {
	return map[string]string{infocSchemaPath: infocSchemaSource}, []string{infocSchemaPath}
}

// NeuronDecoder uses a caller-owned, immutable descriptor registry. Network
// evidence ownership, HTTP content decoding and flow selection belong to the
// caller; this package only interprets complete RecordIO and infoc payloads.
type NeuronDecoder struct {
	message  protoreflect.MessageDescriptor
	resolver *dynamicpb.Types
}

func NewNeuronDecoder(files *protoregistry.Files) (*NeuronDecoder, error) {
	if files == nil {
		return nil, errors.New("NEURON_INFOC_SCHEMA_REQUIRED")
	}
	descriptor, err := files.FindDescriptorByName("infoc.AppEvent")
	if err != nil {
		return nil, fmt.Errorf("NEURON_INFOC_SCHEMA_REQUIRED: %w", err)
	}
	message, ok := descriptor.(protoreflect.MessageDescriptor)
	if !ok {
		return nil, errors.New("NEURON_INFOC_SCHEMA_NOT_MESSAGE")
	}
	return &NeuronDecoder{message: message, resolver: dynamicpb.NewTypes(files)}, nil
}

// DecodeAppEvent preserves protobuf JSON semantics: original field names,
// decimal strings for int64 values, and no fabricated absent/default fields.
// Unknown protobuf fields remain in the original evidence; they have no JSON
// representation in the supplied schema. Invalid wire data returns an error.
func (d *NeuronDecoder) DecodeAppEvent(payload []byte) (json.RawMessage, error) {
	message := dynamicpb.NewMessage(d.message)
	if err := proto.Unmarshal(payload, message); err != nil {
		return nil, fmt.Errorf("NEURON_APP_EVENT_INVALID: %w", err)
	}
	decoded, err := (protojson.MarshalOptions{UseProtoNames: true, Resolver: d.resolver}).Marshal(message)
	if err != nil {
		return nil, fmt.Errorf("NEURON_APP_EVENT_JSON_INVALID: %w", err)
	}
	return decoded, nil
}

type NeuronEvent struct {
	Offset int               `json:"offset"`
	Meta   map[string][]byte `json:"meta,omitempty"`
	Event  json.RawMessage   `json:"event"`
}

type NeuronDecodeError struct {
	Offset int    `json:"offset"`
	Error  string `json:"error"`
}

// NeuronResult keeps framing failures separate from protobuf failures. Events
// contains only complete records with valid AppEvent payloads. A nonempty
// Issues or Errors list means the batch was not decoded completely.
type NeuronResult struct {
	Events  []NeuronEvent       `json:"events"`
	Skipped int                 `json:"skipped"`
	Issues  []RecordIOIssue     `json:"issues,omitempty"`
	Errors  []NeuronDecodeError `json:"errors,omitempty"`
}

func (d *NeuronDecoder) DecodeRecordIO(data []byte) NeuronResult {
	framing := ReadRecordIO(data)
	result := NeuronResult{Events: []NeuronEvent{}, Skipped: framing.Skipped, Issues: framing.Issues}
	for _, record := range framing.Records {
		event, err := d.DecodeAppEvent(record.Payload)
		if err != nil {
			result.Errors = append(result.Errors, NeuronDecodeError{Offset: record.Offset, Error: err.Error()})
			continue
		}
		result.Events = append(result.Events, NeuronEvent{Offset: record.Offset, Meta: record.Meta, Event: event})
	}
	return result
}
