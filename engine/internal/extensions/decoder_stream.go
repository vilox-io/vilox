package extensions

import (
	"encoding/json"
	"errors"
	"strconv"

	"dev.vilox/engine/internal/contracts"
)

// DecoderStreamChunk carries bytes already read and authorized by the caller.
// Sequence is NetworkStreamChunk.sequence (per flow), not the event-log sequence.
type DecoderStreamChunk struct {
	FlowID     string `json:"flowId"`
	Sequence   string `json:"sequence"`
	Kind       string `json:"kind"`
	Direction  string `json:"direction"`
	Offset     string `json:"offset"`
	EvidenceID string `json:"evidenceId"`
	Hash       string `json:"hash"`
	Body       []byte `json:"bodyBase64"`
}

// DecoderStreamRequest is the decoder JSONL protocol shared with plugin
// stream commands. Context is supplied only on init by the package host.
type DecoderStreamRequest struct {
	Type     string              `json:"type"`
	FlowID   string              `json:"flowId"`
	Flow     *contracts.Flow     `json:"flow,omitempty"`
	Context  json.RawMessage     `json:"context,omitempty"`
	Chunk    *DecoderStreamChunk `json:"chunk,omitempty"`
	Complete *bool               `json:"complete,omitempty"`
}

type DecoderStreamResponse struct {
	Type              string         `json:"type"`
	FlowID            string         `json:"flowId"`
	Sequence          string         `json:"sequence"`
	Pending           bool           `json:"pending"`
	Terminal          bool           `json:"terminal"`
	Complete          bool           `json:"complete"`
	SourceEvidenceIDs []string       `json:"sourceEvidenceIds"`
	Output            map[string]any `json:"output"`
}

// DecoderStreamCursor validates materialized chunk identity and continuity.
// It cannot authorize a workspace or prove evidence ownership; that belongs to
// the caller that reads the immutable evidence before supplying these bytes.
type DecoderStreamCursor struct {
	flowID   string
	sequence int64
	offsets  map[string]int64
	evidence map[string]bool
}

func NewDecoderStreamCursor(flowID string) *DecoderStreamCursor {
	return &DecoderStreamCursor{flowID: flowID, offsets: map[string]int64{}, evidence: map[string]bool{}}
}
func (c *DecoderStreamCursor) Sequence() string           { return strconv.FormatInt(c.sequence, 10) }
func (c *DecoderStreamCursor) HasEvidence(id string) bool { return c.evidence[id] }
func (c *DecoderStreamCursor) Accept(chunk DecoderStreamChunk) error {
	sequence, err := strconv.ParseInt(chunk.Sequence, 10, 64)
	if err != nil || chunk.Sequence != strconv.FormatInt(sequence, 10) || sequence != c.sequence+1 || sequence > contracts.MaxNetworkStreamChunks {
		return errors.New("PLUGIN_DECODER_STREAM_SEQUENCE_GAP")
	}
	if chunk.FlowID != c.flowID || c.flowID == "" {
		return errors.New("PLUGIN_DECODER_STREAM_FLOW_MISMATCH")
	}
	if chunk.Direction != "request" && chunk.Direction != "response" || chunk.Kind != "body" && chunk.Kind != "websocket" {
		return errors.New("PLUGIN_DECODER_STREAM_CHUNK_INVALID")
	}
	offset, err := strconv.ParseInt(chunk.Offset, 10, 64)
	if err != nil || offset < 0 || chunk.Offset != strconv.FormatInt(offset, 10) {
		return errors.New("PLUGIN_DECODER_STREAM_OFFSET_INVALID")
	}
	if chunk.EvidenceID == "" || c.evidence[chunk.EvidenceID] {
		return errors.New("PLUGIN_DECODER_STREAM_EVIDENCE_INVALID")
	}
	if chunk.Kind == "body" {
		if offset != c.offsets[chunk.Direction] {
			return errors.New("PLUGIN_DECODER_STREAM_OFFSET_GAP")
		}
		if int64(len(chunk.Body)) > int64(contracts.MaxCapturedBodyBytes)-offset {
			return errors.New("PLUGIN_DECODER_STREAM_BODY_BUDGET_EXCEEDED")
		}
	} else if offset != 0 {
		return errors.New("PLUGIN_DECODER_STREAM_OFFSET_INVALID")
	}
	if chunk.Kind == "body" {
		c.offsets[chunk.Direction] += int64(len(chunk.Body))
	}
	c.evidence[chunk.EvidenceID], c.sequence = true, sequence
	return nil
}
