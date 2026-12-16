package extensions

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/sdk/stream"
)

// DecodeStream runs one decoder stream process using the SDK JSONL protocol.
// The returned map is the aggregated FlowDecodeOutput. Callers wrap it as the
// output field of their declared network result.
func (m Manager) DecodeStream(ctx context.Context, id, version, decoderID string, flow json.RawMessage, chunks []stream.DecoderStreamChunk, complete bool, configuration []byte) (Installed, map[string]any, error) {
	flowID, err := decoderStreamFlowID(flow)
	if err != nil {
		return Installed{}, nil, err
	}
	var p Installed
	var release func()
	if version != "" {
		p, release, err = m.acquireVersion(id, version, false)
	} else {
		p, release, err = m.Acquire(id)
	}
	if err != nil {
		return Installed{}, nil, err
	}
	defer release()
	var selected *Decoder
	for _, decoder := range p.Decoders {
		if decoder.ID == decoderID {
			value := decoder
			selected = &value
			break
		}
	}
	if selected == nil || selected.StreamCommand == "" {
		return p, nil, errors.New("PLUGIN_DECODER_STREAM_NOT_DECLARED")
	}
	if len(configuration) != 0 {
		if err := validateDecoderContext(p, *selected, configuration); err != nil {
			return p, nil, err
		}
	}
	schema, err := readDecoderSchema(p, selected.SchemaPath, "PLUGIN_DECODER_SCHEMA_INVALID", "PLUGIN_DECODER_SCHEMA_INVALID")
	if err != nil {
		return p, nil, err
	}
	session := &decoderStreamSession{
		flowID:           flowID,
		cursor:           stream.NewDecoderStreamCursor(flowID),
		acceptedEvidence: map[string]bool{},
		schema:           schema,
		sections:         []any{},
	}
	codes := processCodes{
		outputTooLarge:  "PLUGIN_DECODER_STREAM_OUTPUT_TOO_LARGE",
		stderrTruncated: "PLUGIN_DECODER_STREAM_STDERR_TRUNCATED",
		cancelled:       "PLUGIN_DECODER_STREAM_CANCELLED",
		deadline:        "PLUGIN_DECODER_STREAM_DEADLINE_EXCEEDED",
		failed:          "PLUGIN_DECODER_STREAM_EXECUTION_FAILED",
	}
	err = m.executeStream(ctx, p, strings.Fields(selected.StreamCommand), codes, func(input io.Writer, stdout io.Reader) (bool, error) {
		budget := &decoderStreamBudgetReader{reader: stdout, remaining: contracts.RPCResponseBytes}
		session.scanner = bufio.NewScanner(budget)
		session.scanner.Buffer(make([]byte, 4096), contracts.RPCResponseBytes)
		init := stream.DecoderStreamRequest{Type: "init", FlowID: flowID, Flow: flow}
		if len(configuration) != 0 {
			init.Context = json.RawMessage(configuration)
		}
		terminal, err := session.exchange(ctx, input, init)
		if err != nil || terminal {
			return terminal, err
		}
		for index := range chunks {
			chunk := chunks[index]
			if err := session.cursor.Accept(chunk); err != nil {
				return false, err
			}
			session.acceptedEvidence[chunk.EvidenceID] = true
			request := stream.DecoderStreamRequest{Type: "chunk", FlowID: flowID, Chunk: &chunk}
			terminal, err = session.exchange(ctx, input, request)
			if err != nil || terminal {
				return terminal, err
			}
		}
		endComplete := complete
		end := stream.DecoderStreamRequest{Type: "end", FlowID: flowID, Complete: &endComplete}
		return session.exchange(ctx, input, end)
	})
	if err != nil {
		return p, nil, err
	}
	aggregate := session.aggregate()
	if contracts.Validate("FlowDecodeOutput", aggregate) != nil || contracts.ValidateJSONSchema(schema, aggregate) != nil {
		return p, nil, errors.New("PLUGIN_DECODER_STREAM_OUTPUT_SCHEMA_MISMATCH")
	}
	return p, aggregate, nil
}

func decoderStreamFlowID(flow json.RawMessage) (string, error) {
	var object map[string]json.RawMessage
	if len(flow) == 0 || json.Unmarshal(flow, &object) != nil || object == nil {
		return "", errors.New("PLUGIN_DECODER_STREAM_FLOW_REQUIRED")
	}
	raw, ok := object["flowId"]
	if !ok {
		return "", errors.New("PLUGIN_DECODER_STREAM_FLOW_REQUIRED")
	}
	var flowID string
	if json.Unmarshal(raw, &flowID) != nil || flowID == "" {
		return "", errors.New("PLUGIN_DECODER_STREAM_FLOW_REQUIRED")
	}
	return flowID, nil
}

type decoderStreamSession struct {
	flowID           string
	cursor           *stream.DecoderStreamCursor
	acceptedEvidence map[string]bool
	schema           map[string]any
	scanner          *bufio.Scanner
	sections         []any
	decoded          bool
	partial          bool
	unsupported      bool
	hasError         bool
	complete         bool
}

func (s *decoderStreamSession) exchange(ctx context.Context, input io.Writer, request stream.DecoderStreamRequest) (bool, error) {
	encoded, err := json.Marshal(request)
	if err != nil {
		return false, errors.New("PLUGIN_DECODER_STREAM_INPUT_INVALID")
	}
	if len(encoded)+1 > contracts.RPCRequestBytes {
		return false, errors.New("PLUGIN_DECODER_STREAM_INPUT_TOO_LARGE")
	}
	line := append(encoded, '\n')
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, err := input.Write(line); err != nil {
		return false, errors.New("PLUGIN_DECODER_STREAM_WRITE_FAILED")
	}
	if !s.scanner.Scan() {
		if err := s.scanner.Err(); err != nil {
			if errors.Is(err, errDecoderStreamOutputLimit) || errors.Is(err, bufio.ErrTooLong) {
				return false, errDecoderStreamOutputLimit
			}
			return false, errors.New("PLUGIN_DECODER_STREAM_OUTPUT_INVALID")
		}
		return false, io.EOF
	}
	raw := s.scanner.Bytes()
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil || envelope == nil {
		return false, errors.New("PLUGIN_DECODER_STREAM_OUTPUT_INVALID")
	}
	for _, name := range []string{"pending", "terminal", "complete"} {
		value, ok := envelope[name]
		value = bytes.TrimSpace(value)
		if !ok || !bytes.Equal(value, []byte("true")) && !bytes.Equal(value, []byte("false")) {
			return false, errors.New("PLUGIN_DECODER_STREAM_OUTPUT_INVALID")
		}
	}
	var response stream.DecoderStreamResponse
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if decoder.Decode(&response) != nil || decoder.Decode(new(any)) != io.EOF {
		return false, errors.New("PLUGIN_DECODER_STREAM_OUTPUT_INVALID")
	}
	if response.Output == nil {
		return false, errors.New("PLUGIN_DECODER_STREAM_OUTPUT_INVALID")
	}
	if response.Type != request.Type || response.FlowID != s.flowID || response.Sequence != s.cursor.Sequence() || response.Output["flowId"] != s.flowID {
		return false, errors.New("PLUGIN_DECODER_STREAM_RESPONSE_ID_MISMATCH")
	}
	if contracts.Validate("FlowDecodeOutput", response.Output) != nil || contracts.ValidateJSONSchema(s.schema, response.Output) != nil {
		return false, errors.New("PLUGIN_DECODER_STREAM_OUTPUT_SCHEMA_MISMATCH")
	}
	status, ok := response.Output["status"].(string)
	if !ok {
		return false, errors.New("PLUGIN_DECODER_STREAM_OUTPUT_SCHEMA_MISMATCH")
	}
	sections, ok := response.Output["sections"].([]any)
	if !ok {
		return false, errors.New("PLUGIN_DECODER_STREAM_OUTPUT_SCHEMA_MISMATCH")
	}
	if response.SourceEvidenceIDs == nil {
		return false, errors.New("PLUGIN_DECODER_STREAM_EVIDENCE_INVALID")
	}
	declared := make(map[string]bool, len(response.SourceEvidenceIDs))
	for _, id := range response.SourceEvidenceIDs {
		if !s.acceptedEvidence[id] || declared[id] {
			return false, errors.New("PLUGIN_DECODER_STREAM_EVIDENCE_INVALID")
		}
		declared[id] = true
	}
	for _, item := range sections {
		section, ok := item.(map[string]any)
		if !ok {
			return false, errors.New("PLUGIN_DECODER_STREAM_OUTPUT_SCHEMA_MISMATCH")
		}
		s.recordStatus(section["status"])
		rawIDs, present := section["evidenceIds"]
		if !present {
			continue
		}
		ids, ok := rawIDs.([]any)
		if !ok {
			return false, errors.New("PLUGIN_DECODER_STREAM_EVIDENCE_INVALID")
		}
		for _, rawID := range ids {
			id, ok := rawID.(string)
			if !ok || !declared[id] {
				return false, errors.New("PLUGIN_DECODER_STREAM_EVIDENCE_INVALID")
			}
		}
	}
	notDecoded := status == "partial" || status == "unsupported" || status == "error"
	isEnd := request.Type == "end"
	if response.Complete && (!response.Terminal || response.Pending || !isEnd || request.Complete == nil || !*request.Complete || status != "decoded") {
		return false, errors.New("PLUGIN_DECODER_STREAM_SETTLEMENT_INVALID")
	}
	if isEnd && (!response.Terminal || request.Complete != nil && !*request.Complete && !notDecoded) {
		return false, errors.New("PLUGIN_DECODER_STREAM_SETTLEMENT_INVALID")
	}
	if response.Terminal && response.Pending && !notDecoded {
		return false, errors.New("PLUGIN_DECODER_STREAM_SETTLEMENT_INVALID")
	}
	s.sections = append(s.sections, sections...)
	// Empty successful frames acknowledge the protocol, not decoded data.
	if status != "decoded" || response.Complete {
		s.recordStatus(status)
	}
	s.complete = response.Complete
	return response.Terminal, nil
}

func (s *decoderStreamSession) recordStatus(status any) {
	switch status {
	case "decoded":
		s.decoded = true
	case "partial":
		s.partial = true
	case "error":
		s.hasError = true
	case "unsupported":
		s.unsupported = true
	}
}

func (s *decoderStreamSession) aggregate() map[string]any {
	status := "unsupported"
	switch {
	case s.partial || s.decoded && (!s.complete || s.hasError || s.unsupported):
		status = "partial"
	case s.hasError:
		status = "error"
	case s.decoded:
		status = "decoded"
	}
	return map[string]any{
		"schemaVersion": json.Number("1"),
		"flowId":        s.flowID,
		"status":        status,
		"sections":      s.sections,
	}
}

var errDecoderStreamOutputLimit = errors.New("PLUGIN_DECODER_STREAM_OUTPUT_TOO_LARGE")

type decoderStreamBudgetReader struct {
	reader    io.Reader
	remaining int64
}

func (r *decoderStreamBudgetReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		var probe [1]byte
		n, err := r.reader.Read(probe[:])
		if n > 0 {
			return 0, errDecoderStreamOutputLimit
		}
		return 0, err
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.reader.Read(p)
	r.remaining -= int64(n)
	return n, err
}
