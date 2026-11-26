package netplane

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

// Observation completeness describes the captured exchange, independently of
// the smaller set of responses that the Mock contract can reproduce.
func (n *Netplane) recordingObservation(ctx context.Context, workspace string, flow contracts.Flow, reserve func(int) error) (contracts.NetworkRecordedEntry, bool, error) {
	entry := contracts.NetworkRecordedEntry{Flow: flow, EvidenceRefs: recordingFlowRefs(flow)}
	if flow.Lifecycle != "closed" || flow.Incomplete || flow.Truncated || flow.Error != "" || !flow.RequestComplete || flow.ExchangeRef == "" {
		return entry, false, nil
	}
	raw, complete, release, err := n.recordingEvidence(ctx, workspace, flow.ExchangeRef)
	if err != nil || !complete {
		return entry, false, err
	}
	defer release()
	if err := reserve(len(raw)*4 + 256); err != nil {
		return entry, false, err
	}
	var exchange contracts.NetworkExchange
	if err := contracts.DecodeJSON(raw, &exchange); err != nil {
		return entry, false, err
	}
	if exchange.FlowID != flow.FlowID || exchange.Request.Method != flow.Method || exchange.Request.URL != flow.URL {
		return entry, false, errors.New("NETWORK_RECORDING_EXCHANGE_MISMATCH")
	}
	websocket := flow.Status == http.StatusSwitchingProtocols
	// A synthetic response has no upstream exchange. Upgraded responses have
	// frame evidence rather than an HTTP response body; declared bodies still
	// carry their own strict hash/size proof.
	bodies := []struct {
		ref, hash, size string
		grpc            bool
		encoding        string
	}{
		{flow.RequestBodyRef, flow.RequestHash, flow.RequestSize, flow.Grpc, http.Header(exchange.Request.Headers).Get("Grpc-Encoding")},
	}
	if exchange.ForwardedRequest.Method != "" || flow.ForwardedRequestHash != "" || flow.ForwardedRequestBodyRef != "" {
		bodies = append(bodies, struct {
			ref, hash, size string
			grpc            bool
			encoding        string
		}{flow.ForwardedRequestBodyRef, flow.ForwardedRequestHash, flow.ForwardedRequestSize, flow.Grpc, http.Header(exchange.ForwardedRequest.Headers).Get("Grpc-Encoding")})
	}
	if !websocket || flow.ResponseHash != "" || flow.ResponseBodyRef != "" {
		if exchange.Response.Status != 0 || flow.ResponseHash != "" || flow.ResponseBodyRef != "" {
			encoding := http.Header(exchange.Response.Headers).Get("Grpc-Encoding")
			if flow.Grpc && exchange.Response.Status == 0 && exchange.DeliveredResponse.Status != 0 &&
				flow.ResponseHash != "" && flow.ResponseHash == flow.DeliveredResponseHash &&
				flow.ResponseSize == flow.DeliveredResponseSize {
				// A synthetic response has no upstream headers. The response
				// and delivered slots retain the same body, so validate its
				// framing with the actual delivered encoding.
				encoding = http.Header(exchange.DeliveredResponse.Headers).Get("Grpc-Encoding")
			}
			bodies = append(bodies, struct {
				ref, hash, size string
				grpc            bool
				encoding        string
			}{flow.ResponseBodyRef, flow.ResponseHash, flow.ResponseSize, flow.Grpc, encoding})
		}
	}
	if !websocket || flow.DeliveredResponseHash != "" || flow.DeliveredResponseBodyRef != "" {
		bodies = append(bodies, struct {
			ref, hash, size string
			grpc            bool
			encoding        string
		}{flow.DeliveredResponseBodyRef, flow.DeliveredResponseHash, flow.DeliveredResponseSize, flow.Grpc, http.Header(exchange.DeliveredResponse.Headers).Get("Grpc-Encoding")})
	}
	for _, body := range bodies {
		complete, err := n.recordingBody(ctx, workspace, body.ref, body.hash, body.size, func(raw []byte) (bool, error) {
			if !body.grpc {
				return true, nil
			}
			scope := &rewriteScope{pool: n.ruleMemory, workspace: workspace}
			defer scope.close()
			if err := scope.validateGRPCWire(ctx, raw, body.encoding); err != nil {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				if errors.Is(err, errRewriteMemory) {
					return false, err
				}
				return false, nil
			}
			return true, nil
		})
		if err != nil || !complete {
			return entry, false, err
		}
	}
	if flow.Grpc {
		for _, response := range []contracts.NetworkResponseMetadata{exchange.Response, exchange.DeliveredResponse} {
			if response.Status == 0 {
				continue
			}
			if response.GrpcTrailersOnly == nil {
				return entry, false, nil
			}
			terminal := response.Trailers
			if *response.GrpcTrailersOnly {
				terminal = response.Headers
			}
			if _, err := grpcMockStatus(Rule{Trailers: replayHeaders(terminal, true)}); err != nil {
				return entry, false, nil
			}
		}
	}
	complete, err = n.recordingStream(ctx, workspace, flow, reserve)
	if err != nil || !complete {
		return entry, false, err
	}
	for _, ref := range []string{flow.RequestDecodedBodyRef, flow.ResponseDecodedBodyRef} {
		if ref != "" {
			_, complete, release, err := n.recordingEvidence(ctx, workspace, ref)
			if err != nil || !complete {
				return entry, false, err
			}
			release()
		}
	}
	return entry, true, nil
}

func recordingFlowRefs(flow contracts.Flow) []string {
	refs := map[string]bool{}
	for _, ref := range []string{flow.ExchangeRef, flow.RequestBodyRef, flow.ForwardedRequestBodyRef, flow.ResponseBodyRef, flow.DeliveredResponseBodyRef, flow.RequestDecodedBodyRef, flow.ResponseDecodedBodyRef} {
		if ref != "" {
			refs[ref] = true
		}
	}
	for _, ref := range flow.StreamEvidenceRefs {
		refs[ref] = true
	}
	result := make([]string, 0, len(refs))
	for ref := range refs {
		result = append(result, ref)
	}
	sort.Strings(result)
	return result
}

// The evidence owner verifies workspace, availability and object integrity.
// Its declared size/hash and truncation are also part of the observation.
func (n *Netplane) recordingEvidence(ctx context.Context, workspace, ref string) ([]byte, bool, func(), error) {
	raw, item, release, err := n.Evidence.ReadOwned(ctx, ref, workspace)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, false, nil, nil
		}
		if item.Availability != "" && item.Availability != "available" {
			return nil, false, nil, nil
		}
		return nil, false, nil, err
	}
	if item.Truncated || item.Size != strconv.Itoa(len(raw)) || item.Hash != digest.Hash(raw) {
		release()
		return nil, false, nil, nil
	}
	return raw, true, release, nil
}

func (n *Netplane) recordingBody(ctx context.Context, workspace, ref, hash, size string, consume func([]byte) (bool, error)) (bool, error) {
	var raw []byte
	if ref != "" {
		body, complete, release, err := n.recordingEvidence(ctx, workspace, ref)
		if err != nil || !complete {
			return false, err
		}
		defer release()
		raw = body
	}
	if size != strconv.Itoa(len(raw)) || hash != digest.Hash(raw) {
		return false, nil
	}
	if consume != nil {
		return consume(raw)
	}
	return true, nil
}

func (n *Netplane) recordingStream(ctx context.Context, workspace string, flow contracts.Flow, reserve func(int) error) (bool, error) {
	if flow.StreamChunkCount != int64(len(flow.StreamEvidenceRefs)) {
		return false, nil
	}
	var after, sequence, frames int64
	directionFrames := map[string]int64{"request": 0, "response": 0}
	closed := map[string]bool{}
	for {
		rows, _, more, err := n.DB.NetworkRows(ctx, "network_stream_chunk", workspace, "flow", flow.FlowID, after, 0, 100, false, flow.StreamEvidenceRefs)
		if err != nil {
			return false, err
		}
		for _, row := range rows {
			var chunk contracts.NetworkStreamChunk
			if err := contracts.DecodeJSON(row.Body, &chunk); err != nil {
				return false, err
			}
			sequence++
			if sequence > flow.StreamChunkCount || chunk.Sequence != strconv.FormatInt(sequence, 10) || chunk.FlowID != flow.FlowID || chunk.BindingID != flow.BindingID || chunk.SessionID != flow.SessionID || chunk.DeviceID != flow.DeviceID || chunk.EvidenceID != flow.StreamEvidenceRefs[sequence-1] {
				return false, nil
			}
			raw, complete, release, err := n.recordingEvidence(ctx, workspace, chunk.EvidenceID)
			if err != nil || !complete {
				return false, err
			}
			valid, err := func() (bool, error) {
				defer release()
				if chunk.Hash != digest.Hash(raw) || chunk.Size != strconv.Itoa(len(raw)) {
					return false, nil
				}
				if chunk.Kind != "websocket" {
					return chunk.Kind == "body", nil
				}
				if err := reserve(len(raw)*3 + 256); err != nil {
					return false, err
				}
				var ws contracts.WebSocketEvidence
				if err := contracts.DecodeJSON(raw, &ws); err != nil {
					return false, err
				}
				if ws.Truncated || ws.Version != 2 || len(ws.Frames) == 0 {
					return false, nil
				}
				if chunk.Direction != "request" && chunk.Direction != "response" {
					return false, nil
				}
				start := directionFrames[chunk.Direction] + 1
				if chunk.FirstFrame != start || chunk.LastFrame != start+int64(len(ws.Frames))-1 {
					return false, nil
				}
				for _, frame := range ws.Frames {
					frames++
					directionFrames[chunk.Direction]++
					if frame.Seq != directionFrames[chunk.Direction] || frame.Direction != chunk.Direction {
						return false, nil
					}
					if frame.Opcode == 8 {
						closed[frame.Direction] = true
					}
				}
				return true, nil
			}()
			if err != nil || !valid {
				return false, err
			}
			after = row.Sequence
		}
		if !more {
			break
		}
	}
	if sequence != flow.StreamChunkCount {
		return false, nil
	}
	if flow.Status == http.StatusSwitchingProtocols {
		return frames == flow.WebsocketFrameCount && closed["request"] && closed["response"], nil
	}
	return frames == 0, nil
}

func recordingReplayUnsupported(flow contracts.Flow) string {
	if flow.Status == http.StatusSwitchingProtocols {
		return "WebSocket frame replay is not supported by the Mock response contract"
	}
	return "The captured response cannot be represented by the Mock response contract"
}
