package bilibili

import (
	"encoding/json"
	"errors"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

const broadcastFrame = "bilibili.broadcast.v1.BroadcastFrame"

type MossFrame struct {
	TargetPath string          `json:"targetPath"`
	Options    json.RawMessage `json:"options,omitempty"`
	TypeURL    string          `json:"typeUrl,omitempty"`
	Body       []byte          `json:"body,omitempty"`
	Decoded    json.RawMessage `json:"decoded,omitempty"`
}

func (p *Protocol) mossMessage(data []byte) (*dynamicpb.Message, error) {
	frame, err := p.message(broadcastFrame)
	if err != nil {
		return nil, err
	}
	// An imported descriptor may replace the snapshot. Validate the fixed
	// envelope contract before accessing typed reflection values.
	fields := frame.Descriptor().Fields()
	path, options, body := fields.ByName("target_path"), fields.ByName("options"), fields.ByName("body")
	if path == nil || path.Kind() != protoreflect.StringKind || path.IsList() ||
		options == nil || options.Message() == nil || options.IsList() || options.Message().FullName() != "bilibili.broadcast.v1.FrameOption" ||
		body == nil || body.Message() == nil || body.IsList() || body.Message().FullName() != "google.protobuf.Any" {
		return nil, errors.New("BILIBILI_MOSS_SCHEMA_INCOMPATIBLE")
	}
	anyFields := body.Message().Fields()
	typeURL, value := anyFields.ByName("type_url"), anyFields.ByName("value")
	if typeURL == nil || typeURL.Kind() != protoreflect.StringKind || typeURL.IsList() ||
		value == nil || value.Kind() != protoreflect.BytesKind || value.IsList() {
		return nil, errors.New("BILIBILI_MOSS_SCHEMA_INCOMPATIBLE")
	}
	if err = proto.Unmarshal(data, frame); err != nil {
		return nil, err
	}
	return frame, nil
}

// DecodeMoss reads one complete, already unframed BroadcastFrame. Unknown Any
// payloads remain available as bytes; known payloads are decoded strictly.
// HTTP/2 DATA reassembly and gRPC framing remain transport responsibilities.
func (p *Protocol) DecodeMoss(data []byte) (MossFrame, error) {
	frame, err := p.mossMessage(data)
	if err != nil {
		return MossFrame{}, err
	}
	fields := frame.Descriptor().Fields()
	result := MossFrame{TargetPath: frame.Get(fields.ByName("target_path")).String()}
	if options := fields.ByName("options"); frame.Has(options) {
		wire, err := proto.Marshal(frame.Get(options).Message().Interface())
		if err != nil {
			return MossFrame{}, err
		}
		result.Options, err = p.Decode("bilibili.broadcast.v1.FrameOption", wire)
		if err != nil {
			return MossFrame{}, err
		}
	}
	field := fields.ByName("body")
	if !frame.Has(field) {
		return result, nil
	}
	body := frame.Get(field).Message()
	result.TypeURL = body.Get(body.Descriptor().Fields().ByName("type_url")).String()
	result.Body = body.Get(body.Descriptor().Fields().ByName("value")).Bytes()
	name := protoreflect.FullName(result.TypeURL[strings.LastIndex(result.TypeURL, "/")+1:])
	if _, err := p.types.FindMessageByName(name); err == nil {
		result.Decoded, err = p.Decode(string(name), result.Body)
		if err != nil {
			return MossFrame{}, err
		}
	}
	return result, nil
}

// RewriteMoss changes only an existing Any body. Unrelated options, target path,
// custom type URL prefixes and unknown wire fields survive the round trip.
func (p *Protocol) RewriteMoss(data []byte, replacement json.RawMessage) ([]byte, error) {
	frame, err := p.mossMessage(data)
	if err != nil {
		return nil, err
	}
	field := frame.Descriptor().Fields().ByName("body")
	if !frame.Has(field) {
		return nil, errors.New("BILIBILI_MOSS_BODY_REQUIRED")
	}
	body := frame.Mutable(field).Message()
	fields := body.Descriptor().Fields()
	typeURL := body.Get(fields.ByName("type_url")).String()
	name := typeURL[strings.LastIndex(typeURL, "/")+1:]
	encoded, err := p.Encode(name, replacement)
	if err != nil {
		return nil, err
	}
	body.Set(fields.ByName("value"), protoreflect.ValueOfBytes(encoded))
	return proto.MarshalOptions{Deterministic: true}.Marshal(frame)
}
