package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"dev.vilox/engine/contracts"
	"dev.vilox/engine/decoderstream"
	"dev.vilox/engine/extensions/bilibili/internal/bilibili"
)

type flowStream struct {
	flow       bilibili.Flow
	protocol   *bilibili.Protocol
	cursor     *decoderstream.DecoderStreamCursor
	directions map[string]*mossDirection
	websocket  map[string]*mossWebsocket
	partial    bool
}

func flowStreamOutput(details bilibili.FlowDetails) map[string]any {
	raw, _ := json.Marshal(details)
	var output map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	_ = decoder.Decode(&output)
	return output
}
func streamResponse(kind, flowID, sequence string) decoderstream.DecoderStreamResponse {
	return decoderstream.DecoderStreamResponse{Type: kind, FlowID: flowID, Sequence: sequence, SourceEvidenceIDs: []string{}, Output: flowStreamOutput(bilibili.FlowDetails{SchemaVersion: 1, FlowID: flowID, Status: "decoded", Sections: []bilibili.FlowSection{}})}
}
func streamSectionError(id, code, message string, refs []string) bilibili.FlowSection {
	return bilibili.FlowSection{ID: id, Kind: "moss", Title: "Moss stream diagnostic", Status: "error", EvidenceIDs: refs, Error: &bilibili.DetailError{Code: code, Message: message}}
}
func streamSections(response *decoderstream.DecoderStreamResponse, sections []bilibili.FlowSection) {
	status := "decoded"
	for _, section := range sections {
		if section.Status != "decoded" {
			status = "partial"
		}
	}
	response.Output = flowStreamOutput(bilibili.FlowDetails{SchemaVersion: 1, FlowID: response.FlowID, Status: status, Sections: sections})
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
func (s *flowStream) mossSection(direction string, index int64, body []byte, compressed bool, refs []string) bilibili.FlowSection {
	section := bilibili.FlowSection{ID: fmt.Sprintf("%s.moss.%d", direction, index), Kind: "moss", Title: direction + " Moss message", EvidenceIDs: refs}
	frame, err := s.protocol.DecodeMoss(body)
	finishSection(&section, map[string]any{"direction": direction, "index": index, "compressed": compressed, "frame": frame}, err)
	if err == nil && frame.TypeURL != "" && frame.Decoded == nil {
		section.Status = "partial"
		section.Error = &bilibili.DetailError{Code: "DESCRIPTOR_REQUIRED", Message: "Unknown Any body retains its original bytes."}
	}
	if section.Status != "decoded" {
		s.partial = true
	}
	return section
}
func (s *flowStream) pending() bool {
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
func (s *flowStream) close() {
	for _, d := range s.directions {
		d.close()
	}
}

func serveFlowStream(ctx context.Context, input io.Reader, output io.Writer, descriptor string) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), contracts.RPCRequestBytes+1)
	encoder := json.NewEncoder(output)
	var session *flowStream
	defer func() {
		if session != nil {
			session.close()
		}
	}()
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var request decoderstream.DecoderStreamRequest
		if len(scanner.Bytes())+1 > contracts.RPCRequestBytes {
			return errors.New("BILIBILI_STREAM_INPUT_TOO_LARGE")
		}
		if err := parse(scanner.Bytes(), &request); err != nil {
			return err
		}
		response := streamResponse(request.Type, request.FlowID, "0")
		sections := []bilibili.FlowSection{}
		if request.Type == "init" {
			var flow bilibili.Flow
			if len(request.Flow) != 0 {
				if err := json.Unmarshal(request.Flow, &flow); err != nil {
					return err
				}
			}
			if session != nil || flow.FlowID == "" || request.FlowID == "" || flow.FlowID != request.FlowID || request.Chunk != nil || request.Complete != nil {
				return errors.New("BILIBILI_STREAM_INIT_INVALID")
			}
			var bundle *bilibili.DescriptorBundle
			var data []byte
			if request.Context != nil {
				var value bilibili.DescriptorBundle
				if err := json.Unmarshal(request.Context, &value); err != nil {
					return err
				}
				bundle = &value
				var err error
				data, err = bilibili.DescriptorContext(value)
				if err != nil {
					return err
				}
			}
			schemas, err := registryWithBytes(ctx, descriptor, data)
			if err != nil {
				return err
			}
			protocol, err := bilibili.NewProtocol(schemas.Files)
			if err != nil {
				return err
			}
			if _, err := url.ParseRequestURI(flow.URL); err != nil {
				return errors.New("BILIBILI_STREAM_FLOW_URL_INVALID")
			}
			session = &flowStream{flow: flow, protocol: protocol, cursor: decoderstream.NewDecoderStreamCursor(request.FlowID), directions: map[string]*mossDirection{}, websocket: map[string]*mossWebsocket{}}
			if bundle != nil {
				section := bilibili.FlowSection{ID: "descriptor.context", Kind: "metadata", Title: "Declared immutable descriptor context"}
				finishSection(&section, map[string]any{"descriptorSource": bundle.Source, "complete": bundle.Complete}, nil)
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
					sections = append(sections, streamSectionError(chunk.Direction+".stream", "STREAM_PROTOCOL_ERROR", err.Error(), session.pendingReferencesFor(chunk.Direction, chunk.EvidenceID)))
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
							sections = append(sections, streamSectionError(direction+".terminal", "INCOMPLETE_FRAME", fmt.Sprint(event.err), refs))
							session.partial = true
						}
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				if session.pending() || !*request.Complete {
					sections = append(sections, streamSectionError("stream.terminal", "INCOMPLETE_STREAM", "The capture ended with pending fragments or incomplete source coverage.", session.pendingReferences()))
					session.partial = true
				}
				if session.partial && len(sections) == 0 {
					sections = append(sections, streamSectionError("stream.terminal", "PARTIAL_DECODE", "Earlier messages contain retained decode diagnostics.", nil))
				}
				response.Complete = *request.Complete && !session.partial && !session.pending()
			default:
				return errors.New("BILIBILI_STREAM_OPERATION_INVALID")
			}
			response.Sequence = session.cursor.Sequence()
		}
		response.Pending = session.pending()
		streamSections(&response, sections)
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

func (s *flowStream) pendingReferences() []string {
	refs := []string{}
	seen := map[string]bool{}
	for _, d := range s.directions {
		for _, span := range d.spans {
			if !seen[span.id] {
				seen[span.id] = true
				refs = append(refs, span.id)
			}
		}
	}
	for _, d := range s.websocket {
		for _, id := range d.refs {
			if !seen[id] {
				seen[id] = true
				refs = append(refs, id)
			}
		}
	}
	return refs
}
func (s *flowStream) body(ctx context.Context, chunk decoderstream.DecoderStreamChunk) ([]bilibili.FlowSection, error) {
	d := s.directions[chunk.Direction]
	if d == nil {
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
		if encoding := headerValue(headers, "content-encoding"); encoding != "" && encoding != "identity" {
			return nil, errors.New("BILIBILI_STREAM_HTTP_CONTENT_ENCODING_REQUIRED")
		}
		encoding := headerValue(headers, "grpc-encoding")
		if err := validateGRPCEncoding(encoding); err != nil {
			return nil, err
		}
		d = newMossDirection(ctx, encoding)
		s.directions[chunk.Direction] = d
	}
	offset, _ := strconv.ParseInt(chunk.Offset, 10, 64)
	d.spans = append(d.spans, mossEvidenceSpan{offset, offset + int64(len(chunk.Body)), chunk.EvidenceID})
	select {
	case d.chunks <- chunk.Body:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	sections := []bilibili.FlowSection{}
	for {
		select {
		case event := <-d.events:
			d.position = event.position
			if event.err != nil {
				return sections, event.err
			}
			if event.drained {
				return sections, nil
			}
			refs := d.references(event.position)
			sections = append(sections, s.mossSection(chunk.Direction, d.index, event.message.Body, event.message.Compressed, refs))
			d.index++
		case <-ctx.Done():
			return sections, ctx.Err()
		}
	}
}

func (s *flowStream) pendingReferencesFor(direction, current string) []string {
	refs := []string{}
	seen := map[string]bool{}
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			refs = append(refs, id)
		}
	}
	if d := s.directions[direction]; d != nil {
		for _, span := range d.spans {
			add(span.id)
		}
	}
	if d := s.websocket[direction]; d != nil {
		for _, id := range d.refs {
			add(id)
		}
	}
	add(current)
	return refs
}
