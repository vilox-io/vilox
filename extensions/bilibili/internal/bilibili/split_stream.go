package bilibili

import (
	"bufio"
	"bytes"
	"compress/flate"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"dev.vilox/engine/extensions/bilibili/internal/netplane"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
)

type splitFlowStream struct {
	flow       Flow
	protocol   *Protocol
	cursor     *extensions.DecoderStreamCursor
	directions map[string]*splitMossDirection
	websocket  map[string]*splitMossWebsocket
	partial    bool
}

type splitMossReadEvent struct {
	message  netplane.GRPCMessage
	position int64
	drained  bool
	err      error
}

type splitMossChunkReader struct {
	ctx        context.Context
	chunks     <-chan []byte
	events     chan<- splitMossReadEvent
	current    []byte
	position   int64
	chunkEnded bool
}

type splitMossDirection struct {
	chunks   chan []byte
	events   chan splitMossReadEvent
	stop     context.CancelFunc
	done     chan struct{}
	boundary int64
	position int64
	index    int64
	spans    []splitMossEvidenceSpan
}

type splitMossEvidenceSpan struct {
	start int64
	end   int64
	id    string
}

type splitMossWebsocketFrame struct {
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

type splitMossWebsocket struct {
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

func ServeFlowStreamCLI(ctx context.Context, input io.Reader, output io.Writer, descriptor string) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), contracts.RPCRequestBytes+1)
	encoder := json.NewEncoder(output)
	var session *splitFlowStream
	defer func() {
		if session != nil {
			session.close()
		}
	}()
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var request extensions.DecoderStreamRequest
		if len(scanner.Bytes())+1 > contracts.RPCRequestBytes {
			return errors.New("BILIBILI_STREAM_INPUT_TOO_LARGE")
		}
		if err := ParseCLIInput(scanner.Bytes(), &request); err != nil {
			return err
		}
		response := splitStreamResponse(request.Type, request.FlowID, "0")
		sections := []FlowSection{}
		if request.Type == "init" {
			var flow Flow
			if len(request.Flow) != 0 {
				if err := json.Unmarshal(request.Flow, &flow); err != nil {
					return err
				}
			}
			if session != nil || flow.FlowID == "" || request.FlowID == "" || flow.FlowID != request.FlowID || request.Chunk != nil || request.Complete != nil {
				return errors.New("BILIBILI_STREAM_INIT_INVALID")
			}
			var bundle *DescriptorBundle
			var data []byte
			if request.Context != nil {
				var value DescriptorBundle
				if err := json.Unmarshal(request.Context, &value); err != nil {
					return err
				}
				bundle = &value
				var err error
				data, err = DescriptorContext(value)
				if err != nil {
					return err
				}
			}
			schemas, err := RegistryBytesCLI(ctx, descriptor, data)
			if err != nil {
				return err
			}
			protocol, err := NewProtocol(schemas.Files)
			if err != nil {
				return err
			}
			if _, err := url.ParseRequestURI(flow.URL); err != nil {
				return errors.New("BILIBILI_STREAM_FLOW_URL_INVALID")
			}
			session = &splitFlowStream{
				flow:       flow,
				protocol:   protocol,
				cursor:     extensions.NewDecoderStreamCursor(request.FlowID),
				directions: map[string]*splitMossDirection{},
				websocket:  map[string]*splitMossWebsocket{},
			}
			if bundle != nil {
				section := FlowSection{ID: "descriptor.context", Kind: "metadata", Title: "Declared immutable descriptor context"}
				FinishFlowSection(&section, map[string]any{"descriptorSource": bundle.Source, "complete": bundle.Complete}, nil)
				sections = append(sections, section)
			}
		} else {
			if session == nil || request.FlowID != session.flow.FlowID || len(request.Flow) != 0 || request.Context != nil {
				return errors.New("BILIBILI_STREAM_FLOW_MISMATCH")
			}
			switch request.Type {
			case "chunk":
				if request.Chunk == nil || request.Complete != nil {
					return errors.New("BILIBILI_STREAM_CHUNK_INVALID")
				}
				chunk := *request.Chunk
				if err := session.cursor.Accept(chunk); err != nil {
					return err
				}
				response.SourceEvidenceIDs = []string{chunk.EvidenceID}
				var err error
				if chunk.Kind == "body" {
					sections, err = session.body(ctx, chunk)
				} else {
					sections, err = session.frames(chunk)
				}
				if err != nil {
					sections = append(sections, splitStreamSectionError(chunk.Direction+".stream", "STREAM_PROTOCOL_ERROR", err.Error(), session.pendingReferencesFor(chunk.Direction, chunk.EvidenceID)))
					session.partial = true
					response.Terminal = true
				}
			case "end":
				if request.Chunk != nil || request.Complete == nil {
					return errors.New("BILIBILI_STREAM_END_INVALID")
				}
				response.Terminal = true
				for _, direction := range []string{"request", "response"} {
					d := session.directions[direction]
					if d == nil {
						continue
					}
					close(d.chunks)
					select {
					case event := <-d.events:
						if !errors.Is(event.err, io.EOF) {
							refs := []string{}
							for _, span := range d.spans {
								refs = append(refs, span.id)
							}
							sections = append(sections, splitStreamSectionError(direction+".terminal", "INCOMPLETE_FRAME", fmt.Sprint(event.err), refs))
							session.partial = true
						}
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				if session.pending() || !*request.Complete {
					sections = append(sections, splitStreamSectionError("stream.terminal", "INCOMPLETE_STREAM", "The capture ended with pending fragments or incomplete source coverage.", session.pendingReferences()))
					session.partial = true
				}
				if session.partial && len(sections) == 0 {
					sections = append(sections, splitStreamSectionError("stream.terminal", "PARTIAL_DECODE", "Earlier messages contain retained decode diagnostics.", nil))
				}
				response.Complete = *request.Complete && !session.partial && !session.pending()
			default:
				return errors.New("BILIBILI_STREAM_OPERATION_INVALID")
			}
			response.Sequence = session.cursor.Sequence()
		}
		response.Pending = session.pending()
		splitStreamSections(&response, sections)
		encoded, err := json.Marshal(response)
		if err != nil || len(encoded)+1 > contracts.RPCResponseBytes {
			return errors.New("BILIBILI_STREAM_OUTPUT_TOO_LARGE")
		}
		if err := encoder.Encode(response); err != nil {
			return err
		}
		if response.Terminal {
			return nil
		}
	}
	if scanner.Err() != nil {
		return scanner.Err()
	}
	return errors.New("BILIBILI_STREAM_END_REQUIRED")
}

func StreamMossCLI(ctx context.Context, input io.Reader, output io.Writer, descriptor, encoding string) error {
	if err := ValidateGRPCEncodingCLI(encoding); err != nil {
		return err
	}
	schemas, err := RegistryCLI(ctx, descriptor)
	if err != nil {
		return err
	}
	protocol, err := NewProtocol(schemas.Files)
	if err != nil {
		return err
	}
	reader := netplane.NewGRPCReader(input, encoding)
	encoder := json.NewEncoder(output)
	for index := 0; ; index++ {
		message, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		frame, err := protocol.DecodeMoss(message.Body)
		result := map[string]any{"index": index, "compressed": message.Compressed, "status": "decoded"}
		if err != nil {
			result["status"] = "error"
			result["error"] = &DetailError{Code: "INVALID_PAYLOAD", Message: err.Error()}
		} else {
			result["frame"] = frame
			if frame.TypeURL != "" && frame.Decoded == nil {
				result["status"] = "partial"
				result["error"] = &DetailError{Code: "DESCRIPTOR_REQUIRED", Message: "Unknown Any body retains its original bytes."}
			}
		}
		if err := encoder.Encode(result); err != nil {
			return err
		}
	}
}

func splitStreamResponse(kind, flowID, sequence string) extensions.DecoderStreamResponse {
	return extensions.DecoderStreamResponse{
		Type:              kind,
		FlowID:            flowID,
		Sequence:          sequence,
		SourceEvidenceIDs: []string{},
		Output:            splitFlowStreamOutput(FlowDetails{SchemaVersion: 1, FlowID: flowID, Status: "decoded", Sections: []FlowSection{}}),
	}
}

func splitFlowStreamOutput(details FlowDetails) map[string]any {
	raw, _ := json.Marshal(details)
	var output map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	_ = decoder.Decode(&output)
	return output
}

func splitStreamSectionError(id, code, message string, refs []string) FlowSection {
	return FlowSection{ID: id, Kind: "moss", Title: "Moss stream diagnostic", Status: "error", EvidenceIDs: refs, Error: &DetailError{Code: code, Message: message}}
}

func splitStreamSections(response *extensions.DecoderStreamResponse, sections []FlowSection) {
	status := "decoded"
	for _, section := range sections {
		if section.Status != "decoded" {
			status = "partial"
		}
	}
	response.Output = splitFlowStreamOutput(FlowDetails{SchemaVersion: 1, FlowID: response.FlowID, Status: status, Sections: sections})
	seen := map[string]bool{}
	refs := []string{}
	for _, id := range response.SourceEvidenceIDs {
		if !seen[id] {
			seen[id] = true
			refs = append(refs, id)
		}
	}
	for _, section := range sections {
		for _, id := range section.EvidenceIDs {
			if !seen[id] {
				seen[id] = true
				refs = append(refs, id)
			}
		}
	}
	response.SourceEvidenceIDs = refs
}

func (s *splitFlowStream) mossSection(direction string, index int64, body []byte, compressed bool, refs []string) FlowSection {
	section := FlowSection{ID: fmt.Sprintf("%s.moss.%d", direction, index), Kind: "moss", Title: direction + " Moss message", EvidenceIDs: refs}
	frame, err := s.protocol.DecodeMoss(body)
	FinishFlowSection(&section, map[string]any{"direction": direction, "index": index, "compressed": compressed, "frame": frame}, err)
	if err == nil && frame.TypeURL != "" && frame.Decoded == nil {
		section.Status = "partial"
		section.Error = &DetailError{Code: "DESCRIPTOR_REQUIRED", Message: "Unknown Any body retains its original bytes."}
	}
	if section.Status != "decoded" {
		s.partial = true
	}
	return section
}

func (s *splitFlowStream) pending() bool {
	for _, direction := range s.directions {
		if direction.position != direction.boundary {
			return true
		}
	}
	for _, direction := range s.websocket {
		if direction.pending() {
			return true
		}
	}
	return false
}

func (s *splitFlowStream) close() {
	for _, direction := range s.directions {
		direction.close()
	}
}

func (s *splitFlowStream) pendingReferences() []string {
	refs := []string{}
	seen := map[string]bool{}
	for _, direction := range s.directions {
		for _, span := range direction.spans {
			if !seen[span.id] {
				seen[span.id] = true
				refs = append(refs, span.id)
			}
		}
	}
	for _, direction := range s.websocket {
		for _, id := range direction.refs {
			if !seen[id] {
				seen[id] = true
				refs = append(refs, id)
			}
		}
	}
	return refs
}

func (s *splitFlowStream) pendingReferencesFor(direction, current string) []string {
	refs := []string{}
	seen := map[string]bool{}
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			refs = append(refs, id)
		}
	}
	if value := s.directions[direction]; value != nil {
		for _, span := range value.spans {
			add(span.id)
		}
	}
	if value := s.websocket[direction]; value != nil {
		for _, id := range value.refs {
			add(id)
		}
	}
	add(current)
	return refs
}

func (s *splitFlowStream) body(ctx context.Context, chunk extensions.DecoderStreamChunk) ([]FlowSection, error) {
	direction := s.directions[chunk.Direction]
	if direction == nil {
		u, err := url.Parse(s.flow.URL)
		if err != nil {
			return nil, err
		}
		message, err := s.protocol.MethodMessage(u.RequestURI(), chunk.Direction)
		if err != nil {
			return nil, err
		}
		if message != "bilibili.broadcast.v1.BroadcastFrame" {
			return nil, errors.New("BILIBILI_STREAM_MOSS_METHOD_REQUIRED")
		}
		headers := s.flow.RequestHeaders
		if chunk.Direction == "response" {
			headers = s.flow.ResponseHeaders
		}
		if encoding := flowHeaderValue(headers, "content-encoding"); encoding != "" && encoding != "identity" {
			return nil, errors.New("BILIBILI_STREAM_HTTP_CONTENT_ENCODING_REQUIRED")
		}
		encoding := flowHeaderValue(headers, "grpc-encoding")
		if err := ValidateGRPCEncodingCLI(encoding); err != nil {
			return nil, err
		}
		direction = newSplitMossDirection(ctx, encoding)
		s.directions[chunk.Direction] = direction
	}
	offset, _ := strconv.ParseInt(chunk.Offset, 10, 64)
	direction.spans = append(direction.spans, splitMossEvidenceSpan{start: offset, end: offset + int64(len(chunk.Body)), id: chunk.EvidenceID})
	select {
	case direction.chunks <- chunk.Body:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	sections := []FlowSection{}
	for {
		select {
		case event := <-direction.events:
			direction.position = event.position
			if event.err != nil {
				return sections, event.err
			}
			if event.drained {
				return sections, nil
			}
			refs := direction.references(event.position)
			sections = append(sections, s.mossSection(chunk.Direction, direction.index, event.message.Body, event.message.Compressed, refs))
			direction.index++
		case <-ctx.Done():
			return sections, ctx.Err()
		}
	}
}

func (s *splitFlowStream) frames(chunk extensions.DecoderStreamChunk) ([]FlowSection, error) {
	var batch struct {
		Version   int                       `json:"version"`
		Frames    []splitMossWebsocketFrame `json:"frames"`
		Truncated bool                      `json:"truncated"`
	}
	if err := ParseCLIInput(chunk.Body, &batch); err != nil {
		return nil, err
	}
	if batch.Version != 2 || batch.Truncated || batch.Frames == nil {
		return nil, errors.New("WEBSOCKET_CAPTURE_BATCH_INVALID")
	}
	direction := s.websocket[chunk.Direction]
	if direction == nil {
		var err error
		direction, err = splitWebsocketCompression(s.flow, chunk.Direction)
		if err != nil {
			return nil, err
		}
		s.websocket[chunk.Direction] = direction
	}
	sections := []FlowSection{}
	for _, frame := range batch.Frames {
		if frame.Direction != chunk.Direction || frame.Seq <= direction.sequence || frame.Masked != (chunk.Direction == "request") {
			return sections, errors.New("WEBSOCKET_FRAME_IDENTITY_INVALID")
		}
		direction.sequence = frame.Seq
		if frame.RSV2 || frame.RSV3 {
			return sections, errors.New("WEBSOCKET_RESERVED_EXTENSION_UNSUPPORTED")
		}
		if frame.Opcode >= 8 {
			if !frame.Fin || frame.RSV1 || len(frame.Payload) > 125 || frame.Opcode != 8 && frame.Opcode != 9 && frame.Opcode != 10 {
				return sections, errors.New("WEBSOCKET_CONTROL_FRAME_INVALID")
			}
			section := FlowSection{ID: fmt.Sprintf("%s.websocket.%d", chunk.Direction, frame.Seq), Kind: "metadata", Title: chunk.Direction + " WebSocket control", EvidenceIDs: []string{chunk.EvidenceID}}
			FinishFlowSection(&section, map[string]any{"direction": chunk.Direction, "frame": frame}, nil)
			sections = append(sections, section)
			if frame.Opcode == 8 {
				direction.closed = true
			}
			continue
		}
		if direction.closed {
			return sections, errors.New("WEBSOCKET_DATA_AFTER_CLOSE")
		}
		if direction.unknownExtension {
			return sections, errors.New("WEBSOCKET_EXTENSION_UNSUPPORTED")
		}
		if frame.Opcode == 0 {
			if !direction.started || frame.RSV1 {
				return sections, errors.New("WEBSOCKET_CONTINUATION_INVALID")
			}
		} else if frame.Opcode == 1 || frame.Opcode == 2 {
			if direction.started {
				return sections, errors.New("WEBSOCKET_FRAGMENT_INTERLEAVED")
			}
			if frame.RSV1 && !direction.deflate {
				return sections, errors.New("WEBSOCKET_COMPRESSION_NOT_NEGOTIATED")
			}
			direction.started, direction.opcode, direction.compressed = true, frame.Opcode, frame.RSV1
		} else {
			return sections, errors.New("WEBSOCKET_OPCODE_UNSUPPORTED")
		}
		if len(frame.Payload) > contracts.MaxCapturedBodyBytes-direction.wire {
			return sections, errors.New("WEBSOCKET_BODY_BUDGET_EXCEEDED")
		}
		direction.wire += len(frame.Payload)
		direction.payload = append(direction.payload, frame.Payload...)
		if len(direction.refs) == 0 || direction.refs[len(direction.refs)-1] != chunk.EvidenceID {
			direction.refs = append(direction.refs, chunk.EvidenceID)
		}
		if !frame.Fin {
			continue
		}
		body := direction.payload
		if direction.compressed {
			var err error
			body, err = direction.inflate(body)
			if err != nil {
				return sections, err
			}
		} else {
			if len(body) > contracts.MaxCapturedBodyBytes-direction.decoded {
				return sections, errors.New("WEBSOCKET_DECODED_BODY_BUDGET_EXCEEDED")
			}
			direction.decoded += len(body)
		}
		if direction.opcode == 2 {
			sections = append(sections, s.mossSection(chunk.Direction, direction.index, body, direction.compressed, direction.refs))
		} else {
			if !utf8.Valid(body) {
				return sections, errors.New("WEBSOCKET_TEXT_UTF8_INVALID")
			}
			section := splitStreamSectionError(fmt.Sprintf("%s.websocket.text.%d", chunk.Direction, direction.index), "BINARY_MOSS_MESSAGE_REQUIRED", "Text data is retained as a WebSocket fact, not interpreted as protobuf.", direction.refs)
			section.Kind = "metadata"
			data, _ := json.Marshal(map[string]any{"direction": chunk.Direction, "text": string(body)})
			section.Data = data
			sections = append(sections, section)
			s.partial = true
		}
		direction.index++
		direction.started = false
		direction.payload = nil
		direction.refs = []string{}
	}
	return sections, nil
}

func (r *splitMossChunkReader) emit(event splitMossReadEvent) bool {
	select {
	case r.events <- event:
		return true
	case <-r.ctx.Done():
		return false
	}
}

func (r *splitMossChunkReader) Read(body []byte) (int, error) {
	for len(r.current) == 0 {
		if r.chunkEnded {
			if !r.emit(splitMossReadEvent{position: r.position, drained: true}) {
				return 0, r.ctx.Err()
			}
			r.chunkEnded = false
		}
		select {
		case next, ok := <-r.chunks:
			if !ok {
				return 0, io.EOF
			}
			r.current = next
			r.chunkEnded = true
		case <-r.ctx.Done():
			return 0, r.ctx.Err()
		}
	}
	n := copy(body, r.current)
	r.current = r.current[n:]
	r.position += int64(n)
	return n, nil
}

func newSplitMossDirection(ctx context.Context, encoding string) *splitMossDirection {
	life, cancel := context.WithCancel(ctx)
	direction := &splitMossDirection{chunks: make(chan []byte), events: make(chan splitMossReadEvent), stop: cancel, done: make(chan struct{})}
	go func() {
		defer close(direction.done)
		source := &splitMossChunkReader{ctx: life, chunks: direction.chunks, events: direction.events}
		reader := netplane.NewGRPCReader(source, encoding)
		for {
			message, err := reader.Next()
			if !source.emit(splitMossReadEvent{message: message, position: source.position, err: err}) || err != nil {
				return
			}
		}
	}()
	return direction
}

func (d *splitMossDirection) close() {
	d.stop()
	<-d.done
}

func (d *splitMossDirection) references(end int64) []string {
	refs := []string{}
	for _, span := range d.spans {
		if span.start < end && span.end > d.boundary {
			refs = append(refs, span.id)
		}
	}
	for len(d.spans) > 0 && d.spans[0].end <= end {
		d.spans = d.spans[1:]
	}
	d.boundary = end
	return refs
}

func (d *splitMossWebsocket) pending() bool {
	return d.started
}

func splitWebsocketCompression(flow Flow, direction string) (*splitMossWebsocket, error) {
	decoder := &splitMossWebsocket{window: 32768, refs: []string{}}
	response := flowHeaderValue(flow.ResponseHeaders, "sec-websocket-extensions")
	if response == "" {
		return decoder, nil
	}
	for _, extension := range strings.Split(response, ",") {
		parts := strings.Split(extension, ";")
		if strings.TrimSpace(parts[0]) != "permessage-deflate" {
			decoder.unknownExtension = true
			continue
		}
		if decoder.deflate {
			return nil, errors.New("WEBSOCKET_EXTENSION_DUPLICATE")
		}
		offered := false
		for _, offer := range strings.Split(flowHeaderValue(flow.RequestHeaders, "sec-websocket-extensions"), ",") {
			if strings.TrimSpace(strings.Split(offer, ";")[0]) == "permessage-deflate" {
				offered = true
			}
		}
		if !offered {
			return nil, errors.New("WEBSOCKET_EXTENSION_NOT_OFFERED")
		}
		decoder.deflate = true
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
					decoder.noContext = true
				}
			case "server_max_window_bits", "client_max_window_bits":
				bits, err := strconv.Atoi(strings.Trim(value, `"`))
				if !hasValue || err != nil || bits < 8 || bits > 15 {
					return nil, errors.New("WEBSOCKET_EXTENSION_PARAMETER_INVALID")
				}
				if direction == "response" && name == "server_max_window_bits" || direction == "request" && name == "client_max_window_bits" {
					decoder.window = 1 << bits
				}
			default:
				return nil, errors.New("WEBSOCKET_EXTENSION_PARAMETER_UNKNOWN")
			}
		}
	}
	return decoder, nil
}

func (d *splitMossWebsocket) inflate(body []byte) ([]byte, error) {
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
