package evidence

import (
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
)

// Bound metadata before Store's serializer allocates it. The constructor is
// trusted Go code, but its returned graph still cannot retain an unbounded
// parent/event payload in a prepared queue. Bounds deliberately include JSON
// escaping and object overhead; they are not a total-process heap limit.
func stageMetadataBudget(docs []store.Doc, events []store.EventData) (int64, error) {
	return metadataBudget(docs, events, false)
}

// MetadataSizeBound lets a multi-step producer charge metadata before calling
// json.Marshal, including the escaping of embedded RawMessages. It does not
// reserve or publish anything; the caller owns its capture-memory reservation.
func MetadataSizeBound(value any) (int64, error) {
	return metadataBudget([]store.Doc{{Value: value}}, nil, true)
}

// Printable ASCII without JSON or HTML escape characters encodes at its
// original length. The fixed allowance still covers quotes, field separators
// and the extra quoting of a Go `json:",string"` field. Keep the worst-case
// charge for anything else, including invalid UTF-8 and control characters.
func metadataStringBound(value string) int64 {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c < ' ' || c > '~' || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			return int64(len(value))*6 + 16
		}
	}
	return int64(len(value)) + 16
}

func metadataBudget(docs []store.Doc, events []store.EventData, freeze bool) (int64, error) {
	limit := int64(contracts.MaxWorkspaceEvidencePublishMemoryBytes)
	var total int64
	consume := func(size int64) error {
		if size < 0 || size > limit-total {
			return errors.New("EVIDENCE_STAGE_METADATA_BUDGET")
		}
		total += size
		return nil
	}
	var walk func(reflect.Value, int) error
	walk = func(value reflect.Value, depth int) error {
		if depth > 128 {
			return errors.New("EVIDENCE_STAGE_METADATA_DEPTH")
		}
		if !value.IsValid() {
			return consume(4)
		}
		if value.Kind() == reflect.Interface {
			if value.IsNil() {
				return consume(4)
			}
			return walk(value.Elem(), depth+1)
		}
		if value.Type() == reflect.TypeOf(json.RawMessage{}) {
			if !value.IsNil() && !json.Valid(value.Bytes()) {
				return errors.New("EVIDENCE_STAGE_INVALID_JSON")
			}
			length := int64(value.Len())
			if freeze {
				// Freezing calls json.Marshal, which can HTML-escape raw JSON.
				length *= 6
			}
			return consume(length + 16)
		}
		if value.Kind() == reflect.Pointer && value.Type().Elem() == reflect.TypeOf(json.RawMessage{}) {
			if value.IsNil() {
				return consume(4)
			}
			return walk(value.Elem(), depth+1)
		}
		if value.Type() == reflect.TypeOf(json.Number("")) {
			raw := value.String()
			var parsed json.Number
			if json.Unmarshal([]byte(raw), &parsed) != nil || parsed.String() != raw || raw == "" || !(raw[0] == '-' || raw[0] >= '0' && raw[0] <= '9') {
				return errors.New("EVIDENCE_STAGE_INVALID_JSON_NUMBER")
			}
			return consume(int64(value.Len()) + 16)
		}
		// json.Marshal also invokes pointer receiver methods on addressable
		// slice/struct elements. Those remain callbacks even for host metadata.
		if value.CanAddr() && value.Addr().CanInterface() {
			if _, ok := value.Addr().Interface().(json.Marshaler); ok {
				return errors.New("EVIDENCE_STAGE_CUSTOM_SERIALIZER_REJECTED")
			}
			if _, ok := value.Addr().Interface().(encoding.TextMarshaler); ok {
				return errors.New("EVIDENCE_STAGE_CUSTOM_SERIALIZER_REJECTED")
			}
		}
		if value.CanInterface() {
			if _, ok := value.Interface().(json.Marshaler); ok {
				return errors.New("EVIDENCE_STAGE_CUSTOM_SERIALIZER_REJECTED")
			}
			if _, ok := value.Interface().(encoding.TextMarshaler); ok {
				return errors.New("EVIDENCE_STAGE_CUSTOM_SERIALIZER_REJECTED")
			}
		}
		switch value.Kind() {
		case reflect.Pointer:
			if value.IsNil() {
				return consume(4)
			}
			return walk(value.Elem(), depth+1)
		case reflect.String:
			return consume(metadataStringBound(value.String()))
		case reflect.Bool:
			return consume(8)
		case reflect.Float32, reflect.Float64:
			if math.IsNaN(value.Float()) || math.IsInf(value.Float(), 0) {
				return errors.New("EVIDENCE_STAGE_NONFINITE_NUMBER")
			}
			return consume(32)
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			return consume(32)
		case reflect.Slice, reflect.Array:
			if value.Kind() == reflect.Slice && value.IsNil() {
				return consume(4)
			}
			if value.Type().Elem().Kind() == reflect.Uint8 {
				return consume(int64(value.Len())*2 + 16)
			}
			if err := consume(16); err != nil {
				return err
			}
			for i := 0; i < value.Len(); i++ {
				if err := walk(value.Index(i), depth+1); err != nil {
					return err
				}
			}
			return nil
		case reflect.Map:
			if value.IsNil() {
				return consume(4)
			}
			switch value.Type().Key().Kind() {
			case reflect.String, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			default:
				return errors.New("EVIDENCE_STAGE_MAP_KEY_REJECTED")
			}
			if err := consume(16); err != nil {
				return err
			}
			iterator := value.MapRange()
			for iterator.Next() {
				if err := walk(iterator.Key(), depth+1); err != nil {
					return err
				}
				if err := walk(iterator.Value(), depth+1); err != nil {
					return err
				}
			}
			return nil
		case reflect.Struct:
			if err := consume(16); err != nil {
				return err
			}
			kind := value.Type()
			for i := 0; i < kind.NumField(); i++ {
				field := kind.Field(i)
				tag := strings.Split(field.Tag.Get("json"), ",")
				name := tag[0]
				if name == "-" {
					continue
				}
				if field.PkgPath != "" {
					embedded := field.Type
					if embedded.Kind() == reflect.Pointer {
						embedded = embedded.Elem()
					}
					// Match encoding/json: exported children of an unexported
					// anonymous struct still participate in serialization.
					if !field.Anonymous || embedded.Kind() != reflect.Struct {
						continue
					}
				}
				if freeze {
					for _, option := range tag[1:] {
						if option == "omitzero" {
							zeroer := reflect.TypeFor[interface{ IsZero() bool }]()
							if field.Type.Implements(zeroer) || reflect.PointerTo(field.Type).Implements(zeroer) {
								return errors.New("EVIDENCE_STAGE_CUSTOM_SERIALIZER_REJECTED")
							}
						}
					}
				}
				if name == "" {
					name = field.Name
				}
				if err := consume(metadataStringBound(name)); err != nil {
					return err
				}
				if err := walk(value.Field(i), depth+1); err != nil {
					return err
				}
			}
			return nil
		default:
			return errors.New("EVIDENCE_STAGE_METADATA_TYPE_REJECTED")
		}
	}
	// Freezing replaces each top-level value with an owned RawMessage. Its
	// wrapper is additional even when the original value is false/typed nil.
	var wrapper int64
	if freeze {
		wrapper = 16
	}
	for _, doc := range docs {
		if err := consume(int64(len(doc.Kind)+len(doc.ID)+len(doc.Workspace))*6 + 128 + wrapper); err != nil {
			return 0, err
		}
		if err := walk(reflect.ValueOf(doc.Value), 0); err != nil {
			return 0, err
		}
	}
	for _, event := range events {
		if err := consume(int64(len(event.Kind)+len(event.Subject)+len(event.Workspace))*6 + 128 + wrapper); err != nil {
			return 0, err
		}
		if err := walk(reflect.ValueOf(event.Data), 0); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// Charge the full initial Flow plus its returned copy, bounded counter work,
// and maximum decimal decision fields before it can occupy a publisher slot.
func initialNetworkFlowBudget(start *store.InitialNetworkFlow) (int64, error) {
	if start == nil {
		return 0, nil
	}
	if start.Flow.MockState != nil {
		return 0, errors.New("NETWORK_INITIAL_STAGE_INVALID")
	}
	charged := *start
	// Preparation assigns one ev_ + 32-hex identity. Reserve that before
	// admission too, so its known size does not require a later budget grow.
	if charged.Flow.ExchangeRef == "" {
		charged.Flow.ExchangeRef = "ev_00000000000000000000000000000000"
	}
	flow := charged.Flow
	extra := int64(0)
	if request := start.Mock; request != nil {
		if len(request.Counts) == 0 || len(request.Counts) > 128 {
			return 0, errors.New("NETWORK_INITIAL_STAGE_INVALID")
		}
		flow.MockState = &contracts.NetworkMockDecision{StateRef: request.Pin.StateRef, Generation: request.Pin.Generation, ProgramHash: request.Pin.ProgramHash, RuleRevision: request.RuleRevision, RuleID: request.Pin.RuleID, BindingID: request.BindingID, Ordinal: "9223372036854775807", ResponseIndex: 127, Outcome: "passThrough", Exhausted: true}
		extra = 64 << 10 // bounded selected pin/head/generation reads and decision serialization
	}
	docs := []store.Doc{{Value: &charged}, {Value: flow}}
	if source := start.Source; source != nil {
		// charged owns the queued source copy; this also charges its separate
		// immutable document serialization in the initial Flow transaction.
		docs = append(docs, store.Doc{Kind: "network_flow_source", ID: source.FlowID, Workspace: source.WorkspaceID, Value: *source})
	}
	bytes, err := stageMetadataBudget(docs, nil)
	if err != nil {
		return 0, err
	}
	if bytes > int64(contracts.MaxWorkspaceEvidencePublishMemoryBytes)-extra {
		return 0, errors.New("EVIDENCE_STAGE_METADATA_BUDGET")
	}
	return bytes + extra, nil
}
