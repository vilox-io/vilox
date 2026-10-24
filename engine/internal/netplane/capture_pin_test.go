package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestLiveFlowCheckpointIsAtomicallyPinnedAndIdentityBodyIsNotDuplicated(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	finish := make(chan struct{})
	var finishOnce sync.Once
	finishOrigin := func() { finishOnce.Do(func() { close(finish) }) }
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		<-finish
		io.WriteString(w, "last")
	}))
	defer origin.Close()
	defer finishOrigin()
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
	first := make([]byte, 5)
	if _, err = io.ReadFull(response.Body, first); err != nil {
		t.Fatal(err)
	}
	flows, err := sessionFlows(t, n, session.SessionID)
	if err != nil || len(flows) != 1 || flows[0].Lifecycle != "open" {
		t.Fatal(flows, err)
	}
	checkpoint := flows[0].ExchangeRef
	if err = n.Evidence.Collect(ctx, "w", time.Now().Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = evidenceRead(t, n.Evidence, ctx, checkpoint, "w", "reader", true); err != nil {
		t.Fatal("active flow raw checkpoint was collected before its parent finished", err)
	}
	finishOrigin()
	if _, err = io.ReadAll(response.Body); err != nil {
		t.Fatal(err)
	}
	flow := savedFlow(t, n, "w")
	if flow.Incomplete || flow.ResponseBodyRef == "" || flow.ResponseDecodedBodyRef != "" {
		t.Fatal("identity encoding created a fictitious decoded artifact", flow)
	}
	deadline := time.Now().Add(time.Second)
	for {
		n.mu.Lock()
		active := n.listeners[session.SessionID].current.Active.Load()
		n.mu.Unlock()
		if active == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("capture producer did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	state := n.DB.EvidenceState()
	state.Gate.Lock()
	pins := len(state.Leases)
	state.Gate.Unlock()
	if pins != 0 {
		t.Fatal("terminal flow leaked producer pins", pins)
	}
	if err = n.Evidence.Collect(ctx, "w", time.Now().Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var item contracts.EvidenceItem
	if _, err = n.DB.Get(ctx, "evidence", checkpoint, &item); err != nil || item.Availability != "expired" {
		t.Fatal("closed producer pin extended ordinary raw retention", item, err)
	}
}
