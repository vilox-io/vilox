package netplane

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestStreamStateTailsCommittedChunksAfterDrainingWithoutReplay(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	finish := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(finish) }) }
	defer release()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		select {
		case <-finish:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, "last")
	}))
	defer origin.Close()
	session, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	client := proxyClient(t, session)
	defer client.CloseIdleConnections()
	response, err := client.Get(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if _, err := io.ReadFull(response.Body, make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	flows, err := n.BindingFlows(ctx, "w", session.BindingID)
	if err != nil || len(flows) != 1 {
		t.Fatal(flows, err)
	}
	flowID := flows[0].FlowID
	awaitStream(t, n, flowID, 1)
	first, err := n.StreamState(ctx, "w", flowID, "", 1)
	if err != nil || len(first.Chunks) != 1 || !first.Drained || first.Complete || first.NextCursor == "" {
		t.Fatal(first, err)
	}
	empty, err := n.StreamState(ctx, "w", flowID, first.NextCursor, 1)
	if err != nil || len(empty.Chunks) != 0 || !empty.Drained || empty.Complete || empty.NextCursor == "" {
		t.Fatal(empty, err)
	}
	if _, err := n.StreamState(ctx, "foreign", flowID, first.NextCursor, 1); err == nil {
		t.Fatal("foreign cursor exposed stream")
	}
	release()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		t.Fatal(err)
	}
	closed := savedFlow(t, n, "w")
	last, err := n.StreamState(ctx, "w", flowID, empty.NextCursor, 1)
	if err != nil || len(last.Chunks) != 1 || last.Chunks[0].Sequence != "2" || !last.Drained || !last.Complete {
		t.Fatal(last, closed, err)
	}
	end, err := n.StreamState(ctx, "w", flowID, last.NextCursor, 1)
	if err != nil || len(end.Chunks) != 0 || !end.Complete {
		t.Fatal(end, err)
	}
	// Membership loss after the producer's final receipt cannot be an empty
	// complete stream, even though the Flow still carries its original refs.
	if _, err := n.DB.DB.ExecContext(ctx, "DELETE FROM docs WHERE kind='network_stream_chunk' AND id=?", last.Chunks[0].ChunkID); err != nil {
		t.Fatal(err)
	}
	if _, err := n.StreamState(ctx, "w", flowID, empty.NextCursor, 1); err == nil {
		t.Fatal("missing committed member declared complete")
	}
}

func TestStreamStateDoesNotClaimNonstreamedBodyCoverage(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4")
		_, _ = io.WriteString(w, "body")
	}))
	defer origin.Close()
	session, err := n.Open(ctx, Session{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	client := proxyClient(t, session)
	defer client.CloseIdleConnections()
	response, err := client.Get(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	flow := savedFlow(t, n, "w")
	state, err := n.StreamState(ctx, "w", flow.FlowID, "", 10)
	if err != nil || !state.Drained || state.Complete || len(state.Chunks) != 0 || state.Flow.ResponseSize != "4" {
		t.Fatal(state, err)
	}
}
