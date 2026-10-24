package netplane

import (
	"bufio"
	"context"
	"dev.vilox/engine/internal/contracts"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHTTP1BidirectionalUploadRetainsWriterUntilItsActualCompletion(t *testing.T) {
	n := setupNet(t)
	originError := make(chan error, 1)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
			originError <- err
			return
		}
		first := make([]byte, 1)
		if _, err := io.ReadFull(r.Body, first); err != nil || string(first) != "a" {
			originError <- fmt.Errorf("first upload byte: %q: %v", first, err)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(200)
		io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		rest, err := io.ReadAll(r.Body)
		if err != nil || string(rest) != "bc" {
			originError <- fmt.Errorf("remaining upload: %q: %v", rest, err)
			return
		}
		io.WriteString(w, "second")
	}))
	defer origin.Close()
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", session.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := fmt.Fprintf(conn, "POST %s/upload HTTP/1.1\r\nHost: upstream\r\nContent-Length: 3\r\n\r\na", origin.URL); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodPost})
	if err != nil {
		t.Fatal("proxy withheld early response while upload was active", err)
	}
	defer response.Body.Close()
	first := make([]byte, 5)
	if _, err := io.ReadFull(response.Body, first); err != nil || string(first) != "first" {
		t.Fatal("early application response did not reach client", string(first), err)
	}
	n.mu.Lock()
	active := n.listeners[session.SessionID].current.Active.Load()
	n.mu.Unlock()
	if active < 2 {
		t.Fatal("RoundTrip response incorrectly settled its active request writer", active)
	}
	if _, err := io.WriteString(conn, "bc"); err != nil {
		t.Fatal(err)
	}
	last, err := io.ReadAll(response.Body)
	if err != nil || string(last) != "second" {
		t.Fatal(string(last), err)
	}
	flow := savedFlow(t, n, "w")
	if flow.Incomplete || flow.Lifecycle != "closed" || flow.RequestSize != "3" || string(rawEvidence(t, n, flow.RequestBodyRef)) != "abc" {
		t.Fatal("completed bidirectional traffic lost actual producer proof", flow)
	}
	select {
	case err := <-originError:
		t.Fatal(err)
	default:
	}
}

func TestStreamingProxyFlushesFirstMessageBeforeOriginCanSendSecond(t *testing.T) {
	for _, contentType := range []string{"text/event-stream", "application/grpc+proto", "application/octet-stream"} {
		t.Run(contentType, func(t *testing.T) {
			n := setupNet(t)
			receivedFirst := make(chan struct{})
			originFailure := make(chan string, 1)
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", contentType)
				io.WriteString(w, "first")
				w.(http.Flusher).Flush()
				select {
				case <-receivedFirst:
					io.WriteString(w, "second")
				case <-time.After(3 * time.Second):
					originFailure <- "proxy buffered first message until origin completion"
				}
			}))
			defer origin.Close()
			session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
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
			if _, err := io.ReadFull(response.Body, first); err != nil || string(first) != "first" {
				t.Fatal(string(first), err)
			}
			flows, err := sessionFlows(t, n, session.SessionID)
			if err != nil || len(flows) != 1 || flows[0].Lifecycle != "open" || !flows[0].Incomplete || flows[0].ExchangeRef == "" {
				t.Fatal("live stream was invisible or falsely complete", flows, err)
			}
			open := flows[0]
			snapshot := decodedExchange(t, n, open)
			if snapshot.Response.Headers["Content-Type"][0] != contentType || open.ResponseBodyRef != "" {
				t.Fatal("live checkpoint copied body or lost parsed headers", snapshot, open)
			}
			if _, err := n.DecodeProto(context.Background(), "w", "test", contracts.ProtoDecodeParams{FlowID: open.FlowID, EvidenceID: "unavailable"}); err == nil || err.Error() != "PROTO_COMPLETE_FLOW_REQUIRED" {
				t.Fatal("open stream admitted complete typed inspection", err)
			}
			close(receivedFirst)
			rest, err := io.ReadAll(response.Body)
			if err != nil || string(rest) != "second" {
				t.Fatal(string(rest), err)
			}
			closed := savedFlow(t, n, "w")
			if closed.Lifecycle != "closed" || closed.Incomplete || closed.ExchangeRef == open.ExchangeRef || closed.ResponseBodyRef == "" {
				t.Fatal("EOF did not freeze final stream evidence", closed)
			}
			old := decodedExchange(t, n, open)
			if old.FlowID != snapshot.FlowID {
				t.Fatal("open checkpoint was mutated")
			}
			select {
			case reason := <-originFailure:
				t.Fatal(reason)
			default:
			}
		})
	}
}
