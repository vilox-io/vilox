package main

import (
	"bytes"
	"compress/flate"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"dev.vilox/engine/extensions/bilibili/internal/bilibili"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
)

type mossWebsocketFrame struct {
	Direction string `json:"direction"`
	Seq       int64  `json:"seq"`
	Opcode    byte   `json:"opcode"`
	Fin       bool   `json:"fin"`
	RSV1      bool   `json:"rsv1"`
	RSV2      bool   `json:"rsv2"`
	RSV3      bool   `json:"rsv3"`
	Masked    bool   `json:"masked"`
	Payload   []byte `json:"payloadBase64"`
}
type mossWebsocket struct {
	sequence         int64
	opcode           byte
	started          bool
	compressed       bool
	payload          []byte
	refs             []string
	index            int64
	wire             int
	decoded          int
	history          []byte
	deflate          bool
	noContext        bool
	window           int
	unknownExtension bool
	closed           bool
}

func (d *mossWebsocket) pending() bool { return d.started }

// RFC 7692 negotiation is read from the captured handshake, never guessed from
// payload bytes. The decoder keeps each sender's own LZ77 context when agreed.
func websocketCompression(flow contracts.Flow, direction string) (*mossWebsocket, error) {
	d := &mossWebsocket{window: 32768, refs: []string{}}
	response := headerValue(flow.ResponseHeaders, "sec-websocket-extensions")
	if response == "" {
		return d, nil
	}
	for _, extension := range strings.Split(response, ",") {
		parts := strings.Split(extension, ";")
		if strings.TrimSpace(parts[0]) != "permessage-deflate" {
			d.unknownExtension = true
			continue
		}
		if d.deflate {
			return nil, errors.New("WEBSOCKET_EXTENSION_DUPLICATE")
		}
		offered := false
		for _, offer := range strings.Split(headerValue(flow.RequestHeaders, "sec-websocket-extensions"), ",") {
			if strings.TrimSpace(strings.Split(offer, ";")[0]) == "permessage-deflate" {
				offered = true
			}
		}
		if !offered {
			return nil, errors.New("WEBSOCKET_EXTENSION_NOT_OFFERED")
		}
		d.deflate = true
		seen := map[string]bool{}
		for _, parameter := range parts[1:] {
			name, value, hasValue := strings.Cut(strings.TrimSpace(parameter), "=")
			if seen[name] {
				return nil, errors.New("WEBSOCKET_EXTENSION_PARAMETER_DUPLICATE")
			}
			seen[name] = true
			switch name {
			case "server_no_context_takeover", "client_no_context_takeover":
				if hasValue {
					return nil, errors.New("WEBSOCKET_EXTENSION_PARAMETER_INVALID")
				}
				if direction == "response" && name == "server_no_context_takeover" || direction == "request" && name == "client_no_context_takeover" {
					d.noContext = true
				}
			case "server_max_window_bits", "client_max_window_bits":
				bits, err := strconv.Atoi(strings.Trim(value, "\""))
				if !hasValue || err != nil || bits < 8 || bits > 15 {
					return nil, errors.New("WEBSOCKET_EXTENSION_PARAMETER_INVALID")
				}
				if direction == "response" && name == "server_max_window_bits" || direction == "request" && name == "client_max_window_bits" {
					d.window = 1 << bits
				}
			default:
				return nil, errors.New("WEBSOCKET_EXTENSION_PARAMETER_UNKNOWN")
			}
		}
	}
	return d, nil
}
func (d *mossWebsocket) inflate(body []byte) ([]byte, error) {
	// RFC 7692 removes the sync-flush tail. Restore it, then terminate the raw
	// DEFLATE stream with an empty final block for the standard flate reader.
	source := bytes.NewReader(append(body, 0, 0, 255, 255, 1, 0, 0, 255, 255))
	reader := flate.NewReaderDict(source, d.history)
	decoded, err := io.ReadAll(io.LimitReader(reader, int64(contracts.MaxCapturedBodyBytes-d.decoded)+1))
	err = errors.Join(err, reader.Close())
	if err != nil {
		return nil, err
	}
	if source.Len() > 9 {
		return nil, errors.New("WEBSOCKET_COMPRESSED_TRAILING_BYTES")
	}
	if len(decoded) > contracts.MaxCapturedBodyBytes-d.decoded {
		return nil, errors.New("WEBSOCKET_DECODED_BODY_BUDGET_EXCEEDED")
	}
	d.decoded += len(decoded)
	if d.noContext {
		d.history = nil
	} else {
		if len(decoded) >= d.window {
			d.history = bytes.Clone(decoded[len(decoded)-d.window:])
		} else {
			history := append(d.history, decoded...)
			if len(history) > d.window {
				history = history[len(history)-d.window:]
			}
			d.history = bytes.Clone(history)
		}
	}
	return decoded, nil
}
func (s *flowStream) frames(chunk extensions.DecoderStreamChunk) ([]bilibili.FlowSection, error) {
	var batch struct {
		Version   int                  `json:"version"`
		Frames    []mossWebsocketFrame `json:"frames"`
		Truncated bool                 `json:"truncated"`
	}
	if err := parse(chunk.Body, &batch); err != nil {
		return nil, err
	}
	if batch.Version != 2 || batch.Truncated || batch.Frames == nil {
		return nil, errors.New("WEBSOCKET_CAPTURE_BATCH_INVALID")
	}
	d := s.websocket[chunk.Direction]
	if d == nil {
		var err error
		d, err = websocketCompression(s.flow, chunk.Direction)
		if err != nil {
			return nil, err
		}
		s.websocket[chunk.Direction] = d
	}
	sections := []bilibili.FlowSection{}
	for _, frame := range batch.Frames {
		if frame.Direction != chunk.Direction || frame.Seq <= d.sequence || frame.Masked != (chunk.Direction == "request") {
			return sections, errors.New("WEBSOCKET_FRAME_IDENTITY_INVALID")
		}
		d.sequence = frame.Seq
		if frame.RSV2 || frame.RSV3 {
			return sections, errors.New("WEBSOCKET_RESERVED_EXTENSION_UNSUPPORTED")
		}
		if frame.Opcode >= 8 {
			if !frame.Fin || frame.RSV1 || len(frame.Payload) > 125 || frame.Opcode != 8 && frame.Opcode != 9 && frame.Opcode != 10 {
				return sections, errors.New("WEBSOCKET_CONTROL_FRAME_INVALID")
			}
			section := bilibili.FlowSection{ID: fmt.Sprintf("%s.websocket.%d", chunk.Direction, frame.Seq), Kind: "metadata", Title: chunk.Direction + " WebSocket control", EvidenceIDs: []string{chunk.EvidenceID}}
			finishSection(&section, map[string]any{"direction": chunk.Direction, "frame": frame}, nil)
			sections = append(sections, section)
			if frame.Opcode == 8 {
				d.closed = true
			}
			continue
		}
		if d.closed {
			return sections, errors.New("WEBSOCKET_DATA_AFTER_CLOSE")
		}
		if d.unknownExtension {
			return sections, errors.New("WEBSOCKET_EXTENSION_UNSUPPORTED")
		}
		if frame.Opcode == 0 {
			if !d.started || frame.RSV1 {
				return sections, errors.New("WEBSOCKET_CONTINUATION_INVALID")
			}
		} else if frame.Opcode == 1 || frame.Opcode == 2 {
			if d.started {
				return sections, errors.New("WEBSOCKET_FRAGMENT_INTERLEAVED")
			}
			if frame.RSV1 && !d.deflate {
				return sections, errors.New("WEBSOCKET_COMPRESSION_NOT_NEGOTIATED")
			}
			d.started, d.opcode, d.compressed = true, frame.Opcode, frame.RSV1
		} else {
			return sections, errors.New("WEBSOCKET_OPCODE_UNSUPPORTED")
		}
		if len(frame.Payload) > contracts.MaxCapturedBodyBytes-d.wire {
			return sections, errors.New("WEBSOCKET_BODY_BUDGET_EXCEEDED")
		}
		d.wire += len(frame.Payload)
		d.payload = append(d.payload, frame.Payload...)
		if len(d.refs) == 0 || d.refs[len(d.refs)-1] != chunk.EvidenceID {
			d.refs = append(d.refs, chunk.EvidenceID)
		}
		if !frame.Fin {
			continue
		}
		body := d.payload
		if d.compressed {
			var err error
			body, err = d.inflate(body)
			if err != nil {
				return sections, err
			}
		} else {
			if len(body) > contracts.MaxCapturedBodyBytes-d.decoded {
				return sections, errors.New("WEBSOCKET_DECODED_BODY_BUDGET_EXCEEDED")
			}
			d.decoded += len(body)
		}
		if d.opcode == 2 {
			sections = append(sections, s.mossSection(chunk.Direction, d.index, body, d.compressed, d.refs))
		} else {
			if !utf8.Valid(body) {
				return sections, errors.New("WEBSOCKET_TEXT_UTF8_INVALID")
			}
			section := streamSectionError(fmt.Sprintf("%s.websocket.text.%d", chunk.Direction, d.index), "BINARY_MOSS_MESSAGE_REQUIRED", "Text data is retained as a WebSocket fact, not interpreted as protobuf.", d.refs)
			section.Kind = "metadata"
			data, _ := json.Marshal(map[string]any{"direction": chunk.Direction, "text": string(body)})
			section.Data = data
			sections = append(sections, section)
			s.partial = true
		}
		d.index++
		d.started = false
		d.payload = nil
		d.refs = []string{}
	}
	return sections, nil
}
