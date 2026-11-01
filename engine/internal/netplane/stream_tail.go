package netplane

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"dev.vilox/engine/internal/contracts"
)

// StreamState is an internal live-tail view. Unlike a fixed-high page cursor,
// NextCursor remains usable after draining the current committed prefix.
type StreamState struct {
	Flow       contracts.Flow
	Chunks     []contracts.NetworkStreamChunk
	NextCursor string
	Drained    bool
	Complete   bool
	AsOf       string
}

type streamTailCursor struct {
	Page          pageCursor
	RequestBytes  int64
	ResponseBytes int64
}

func (n *Netplane) StreamState(ctx context.Context, workspace, flowID, cursor string, limit int) (StreamState, error) {
	tail := streamTailCursor{Page: pageCursor{Kind: "stream-tail", Workspace: workspace, Scope: "flow", ID: flowID}}
	if cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || len(cursor) > 4096 || contracts.DecodeJSON(raw, &tail) != nil || tail.Page.Kind != "stream-tail" || tail.Page.Workspace != workspace || tail.Page.Scope != "flow" || tail.Page.ID != flowID || tail.Page.After < 0 || tail.Page.High < tail.Page.After || tail.Page.Revision < 0 || tail.RequestBytes < 0 || tail.ResponseBytes < 0 {
			return StreamState{}, errors.New("NETWORK_CURSOR_INVALID")
		}
	}
	c := &tail.Page
	limit, err := pageLimit(limit)
	if err != nil {
		return StreamState{}, err
	}
	value, seq, err := n.DB.Snapshot(ctx, func(ctx context.Context) (any, error) {
		state := StreamState{Chunks: []contracts.NetworkStreamChunk{}}
		if _, err := n.DB.GetInWorkspace(ctx, "flow", flowID, workspace, &state.Flow); err != nil {
			return nil, err
		}
		f := state.Flow
		if f.FlowID != flowID || f.Lifecycle != "open" && f.Lifecycle != "closed" && f.Lifecycle != "interrupted" {
			return nil, errors.New("NETWORK_FLOW_LINEAGE_INVALID")
		}
		if f.StreamChunkCount != int64(len(f.StreamEvidenceRefs)) || c.Revision > f.StreamChunkCount {
			return nil, errors.New("NETWORK_STREAM_SEQUENCE_GAP")
		}
		// High=0 takes the current committed high within this read snapshot.
		// The previous high bounds a completed batch, not future publication.
		rows, high, more, err := n.DB.NetworkRows(ctx, "network_stream_chunk", workspace, "flow", flowID, c.After, 0, limit, false, nil)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			var chunk contracts.NetworkStreamChunk
			if err := contracts.DecodeJSON(row.Body, &chunk); err != nil {
				return nil, err
			}
			sequence, err := strconv.ParseInt(chunk.Sequence, 10, 64)
			if err != nil || chunk.Sequence != strconv.FormatInt(sequence, 10) || sequence != c.Revision+1 || sequence > f.StreamChunkCount {
				return nil, errors.New("NETWORK_STREAM_SEQUENCE_GAP")
			}
			if chunk.FlowID != flowID || chunk.SessionID != f.SessionID || chunk.BindingID != f.BindingID || chunk.DeviceID != f.DeviceID || f.StreamEvidenceRefs[sequence-1] != chunk.EvidenceID {
				return nil, errors.New("NETWORK_STREAM_LINEAGE_INVALID")
			}
			if chunk.Kind == "body" {
				size, err := strconv.ParseInt(chunk.Size, 10, 64)
				if err != nil || size < 0 || size > int64(contracts.MaxCapturedBodyBytes) {
					return nil, errors.New("NETWORK_STREAM_SIZE_INVALID")
				}
				var total *int64
				switch chunk.Direction {
				case "request":
					total = &tail.RequestBytes
				case "response":
					total = &tail.ResponseBytes
				default:
					return nil, errors.New("NETWORK_STREAM_LINEAGE_INVALID")
				}
				if *total > int64(contracts.MaxCapturedBodyBytes)-size {
					return nil, errors.New("NETWORK_STREAM_SIZE_INVALID")
				}
				*total += size
			}
			state.Chunks = append(state.Chunks, chunk)
			c.After, c.Revision = row.Sequence, sequence
		}
		// A deleted committed member is a gap, including an empty terminal page.
		if !more && c.Revision != f.StreamChunkCount {
			return nil, errors.New("NETWORK_STREAM_SEQUENCE_GAP")
		}
		c.High = high
		if c.After > high {
			return nil, errors.New("NETWORK_CURSOR_INVALID")
		}
		encoded, err := json.Marshal(tail)
		if err != nil {
			return nil, err
		}
		state.NextCursor = base64.RawURLEncoding.EncodeToString(encoded)
		state.Drained = !more
		// A non-streamed, fixed-length body may have no chunks at all. Its
		// ordinary body evidence cannot make an empty stream look complete.
		requestBytes, reqErr := strconv.ParseInt(f.RequestSize, 10, 64)
		responseBytes, resErr := strconv.ParseInt(f.ResponseSize, 10, 64)
		if f.Status == http.StatusSwitchingProtocols && f.WebsocketFrameCount > 0 && f.ResponseSize == "" && c.Revision > 0 {
			// The actual WebSocket pump reports frames, not an HTTP response
			// body. Its final Flow follows peer-close receipts and stream drain.
			responseBytes, resErr = 0, nil
		}
		state.Complete = state.Drained && f.Lifecycle == "closed" && f.RequestComplete && !f.Incomplete && !f.Truncated && reqErr == nil && resErr == nil && requestBytes == tail.RequestBytes && responseBytes == tail.ResponseBytes
		return state, nil
	})
	if err != nil {
		return StreamState{}, err
	}
	state := value.(StreamState)
	state.AsOf = seq
	return state, nil
}
