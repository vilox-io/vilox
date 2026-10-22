package netplane

import (
	"bufio"
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime/pprof"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests deliberately do not run in parallel. Each TCP flow is kept open
// at a protocol barrier, so every publisher it created must still be alive.
// Count actual production goroutines without adding a factory hook or counter.
func streamPublisherCount(t *testing.T) int {
	t.Helper()
	var stacks bytes.Buffer
	if err := pprof.Lookup("goroutine").WriteTo(&stacks, 2); err != nil {
		t.Fatal(err)
	}
	return strings.Count(stacks.String(), "created by dev.vilox/engine/internal/netplane.newStreamCapture")
}

func requireStreamPublishers(t *testing.T, count int) {
	t.Helper()
	if got := streamPublisherCount(t); got != count {
		t.Fatalf("live production publishers: got %d, want %d", got, count)
	}
}

func creationSession(t *testing.T, n *Netplane) Session {
	t.Helper()
	s, err := n.Open(t.Context(), Session{WorkspaceID: "w", DeviceID: "creation", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func closeCreationSession(t *testing.T, n *Netplane, s Session) {
	t.Helper()
	if err := n.CloseSession(t.Context(), "w", s.SessionID); err != nil {
		t.Fatal(err)
	}
	var session Session
	if _, err := n.DB.Get(t.Context(), "network_session", s.SessionID, &session); err != nil || session.State != "ended" || session.DeviceID != s.DeviceID || session.BindingID != s.BindingID {
		t.Fatal("session closure was not durable for the original owner", session, err)
	}
	var binding contracts.Binding
	if _, err := n.DB.Get(t.Context(), "binding", s.BindingID, &binding); err != nil || binding.State != "sealed" || binding.Ready || binding.ClosedAt == "" || binding.SessionID != s.SessionID || binding.DeviceID != s.DeviceID {
		t.Fatal("binding was not durably sealed", binding, err)
	}
	var closure contracts.ResourceClosure
	if _, err := n.DB.Get(t.Context(), "closure", s.BindingID, &closure); err != nil || closure.Status != "closed" || closure.Kind != "transport_binding" || closure.OwnerScope != "manual" || closure.OwnerID != s.SessionID || closure.DeviceID != s.DeviceID || closure.ProofRef == "" {
		t.Fatal("exact binding closure receipt was not durable", closure, err)
	}
	n.captureMemory.mu.Lock()
	used := n.captureMemory.used
	n.captureMemory.mu.Unlock()
	if used != 0 {
		t.Fatal("closed real flow retained capture memory", used)
	}
}

func TestStreamCreationFixedLengthHTTPHasNoPublisher(t *testing.T) {
	n := setupNet(t)
	finish := make(chan struct{})
	firstWritten := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(finish) }) }
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "abc" {
			t.Errorf("fixed request body: %q: %v", body, err)
			return
		}
		w.Header().Set("Content-Length", "6")
		io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		close(firstWritten)
		select {
		case <-finish:
			io.WriteString(w, "!")
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(origin.Close)
	t.Cleanup(release)
	s := creationSession(t, n)
	client := proxyClient(t, s)
	t.Cleanup(client.CloseIdleConnections)
	type reply struct {
		body []byte
		err  error
	}
	completed := make(chan reply, 1)
	go func() {
		response, err := client.Post(origin.URL, "text/plain", strings.NewReader("abc"))
		if err != nil {
			completed <- reply{err: err}
			return
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		completed <- reply{body: body, err: err}
	}()
	// Ordinary fixed-length forwarding need not flush each short read. Hold the
	// upstream before its final byte rather than assuming downstream streaming.
	select {
	case <-firstWritten:
	case <-time.After(5 * time.Second):
		t.Fatal("fixed response did not reach the origin barrier")
	}
	requireStreamPublishers(t, 0)
	release()
	result := <-completed
	if result.err != nil || string(result.body) != "first!" {
		t.Fatal(string(result.body), result.err)
	}
	flow := savedFlow(t, n, "w")
	if flow.Incomplete || flow.Lifecycle != "closed" || flow.StreamChunkCount != 0 || len(flow.StreamEvidenceRefs) != 0 || string(rawEvidence(t, n, flow.RequestBodyRef)) != "abc" || string(rawEvidence(t, n, flow.ResponseBodyRef)) != "first!" {
		t.Fatal("fixed traffic or its final evidence changed", flow)
	}
	closeCreationSession(t, n, s)
}

func TestStreamCreationFixedLengthGRPCUploadStartsRequestPublisher(t *testing.T) {
	n := setupNet(t)
	finish := make(chan struct{})
	received := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(finish) }) }
	frame := []byte{0, 0, 0, 0, 3, 'o', 'n', 'e'}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(body, frame) || r.ContentLength != int64(len(frame)) || r.Header.Get("Content-Type") != "application/grpc+proto" {
			t.Errorf("gRPC upload facts: %q length=%d: %v", body, r.ContentLength, err)
			return
		}
		close(received)
		select {
		case <-finish:
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Length", "2")
			io.WriteString(w, "ok")
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(origin.Close)
	t.Cleanup(release)
	s := creationSession(t, n)
	client := proxyClient(t, s)
	t.Cleanup(client.CloseIdleConnections)
	completed := make(chan error, 1)
	go func() {
		response, err := client.Post(origin.URL, "application/grpc+proto", bytes.NewReader(frame))
		if err == nil {
			defer response.Body.Close()
			var body []byte
			body, err = io.ReadAll(response.Body)
			if err == nil && string(body) != "ok" {
				err = fmt.Errorf("ordinary fixed response changed: %q", body)
			}
		}
		completed <- err
	}()
	select {
	case <-received:
	case <-time.After(5 * time.Second):
		t.Fatal("gRPC upload did not reach real origin")
	}
	flows, err := n.BindingFlows(t.Context(), "w", s.BindingID)
	if err != nil || len(flows) != 1 {
		t.Fatal(flows, err)
	}
	page := awaitStream(t, n, flows[0].FlowID, 1)
	if page.Lifecycle != "open" || page.Truncated || page.Chunks[0].Direction != "request" || page.Chunks[0].Hash != privacy.Hash(frame) || !bytes.Equal(rawEvidence(t, n, page.Chunks[0].EvidenceID), frame) {
		t.Fatal("known-length request gRPC eligibility was lost", page)
	}
	requireStreamPublishers(t, 1)
	release()
	if err = <-completed; err != nil {
		t.Fatal(err)
	}
	flow := savedFlow(t, n, "w")
	if flow.Incomplete || flow.Lifecycle != "closed" || flow.StreamChunkCount != 1 || !bytes.Equal(rawEvidence(t, n, flow.RequestBodyRef), frame) || string(rawEvidence(t, n, flow.ResponseBodyRef)) != "ok" {
		t.Fatal("fixed gRPC request changed final capture", flow)
	}
	closeCreationSession(t, n, s)
}

func TestStreamCreationUploadAndEarlyResponseShareOnePublisher(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		t.Run(fmt.Sprintf("chunked=%t", chunked), func(t *testing.T) {
			testStreamCreationLateUpload(t, chunked)
		})
	}
}

func testStreamCreationLateUpload(t *testing.T, chunked bool) {
	t.Helper()
	n := setupNet(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
			t.Error(err)
			return
		}
		first := make([]byte, 1)
		if _, err := io.ReadFull(r.Body, first); err != nil || string(first) != "a" {
			t.Errorf("first upload: %q: %v", first, err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		rest, err := io.ReadAll(r.Body)
		if err != nil || string(rest) != "bc" {
			t.Errorf("late upload: %q: %v", rest, err)
			return
		}
		io.WriteString(w, "second")
	}))
	t.Cleanup(origin.Close)
	s := creationSession(t, n)
	conn, err := net.Dial("tcp", s.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	framing, firstUpload, lastUpload := "Content-Length: 3", "a", "bc"
	chunksBeforeEOF := 1
	if chunked {
		framing, firstUpload, lastUpload = "Transfer-Encoding: chunked", "1\r\na\r\n", "2\r\nbc\r\n0\r\n\r\n"
		chunksBeforeEOF = 2
	}
	if _, err = fmt.Fprintf(conn, "POST %s/upload HTTP/1.1\r\nHost: upstream\r\n%s\r\n\r\n%s", origin.URL, framing, firstUpload); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodPost})
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	first := make([]byte, 5)
	if _, err = io.ReadFull(response.Body, first); err != nil || string(first) != "first" {
		t.Fatal("early response was withheld", string(first), err)
	}
	flows, err := n.BindingFlows(t.Context(), "w", s.BindingID)
	if err != nil || len(flows) != 1 {
		t.Fatal(flows, err)
	}
	page := awaitStream(t, n, flows[0].FlowID, chunksBeforeEOF)
	if page.Lifecycle != "open" || page.Truncated {
		t.Fatal(page)
	}
	requireStreamPublishers(t, 1)
	n.mu.Lock()
	active := n.listeners[s.DeviceID].current.Active.Load()
	n.mu.Unlock()
	if active < 2 {
		t.Fatal("response incorrectly settled still-active upload", active)
	}
	if _, err = io.WriteString(conn, lastUpload); err != nil {
		t.Fatal(err)
	}
	last, err := io.ReadAll(response.Body)
	if err != nil || string(last) != "second" {
		t.Fatal(string(last), err)
	}
	flow := savedFlow(t, n, "w")
	if flow.Incomplete || flow.Lifecycle != "closed" || flow.RequestSize != "3" || string(rawEvidence(t, n, flow.RequestBodyRef)) != "abc" {
		t.Fatal("late upload lost its actual settlement", flow)
	}
	page, err = n.StreamPage(t.Context(), "w", flow.FlowID, "", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	joined := map[string][]byte{}
	for _, chunk := range page.Chunks {
		raw := rawEvidence(t, n, chunk.EvidenceID)
		if chunk.Hash != privacy.Hash(raw) || chunk.Offset != fmt.Sprint(len(joined[chunk.Direction])) {
			t.Fatal("chunk offset/hash changed", chunk)
		}
		joined[chunk.Direction] = append(joined[chunk.Direction], raw...)
	}
	wantRequestChunks := ""
	if chunked {
		wantRequestChunks = "abc"
	}
	if string(joined["request"]) != wantRequestChunks || string(joined["response"]) != "firstsecond" {
		t.Fatal("concurrent directions lost bytes", joined)
	}
	closeCreationSession(t, n, s)
}

func TestStreamCreationClosedPublisherCallbackCannotReopen(t *testing.T) {
	n := setupNet(t)
	capture := testFrameCapture(t, n, "closed-callback")
	defer capture.close()
	producer := capture.stream.body("request")
	producer([]byte("before"))
	if err := capture.stream.close(); err != nil {
		t.Fatal(err)
	}
	var writers sync.WaitGroup
	for i := 0; i < 4; i++ {
		writers.Add(1)
		go func() { defer writers.Done(); producer([]byte("late")) }()
	}
	writers.Wait()
	page, err := n.StreamPage(t.Context(), "w", "closed-callback", "", "", 100)
	if err != nil || len(page.Chunks) != 1 || page.Chunks[0].Offset != "0" || page.Chunks[0].Hash != privacy.Hash([]byte("before")) || string(rawEvidence(t, n, page.Chunks[0].EvidenceID)) != "before" {
		t.Fatal("late callback reopened or changed closed capture", page, err)
	}
	if err = capture.stream.close(); err != nil {
		t.Fatal(err)
	}
}

func TestStreamCreationResponseFirstChunkIsVisibleBeforeEOF(t *testing.T) {
	for _, contentType := range []string{"text/event-stream", "application/grpc+proto", "application/octet-stream"} {
		t.Run(contentType, func(t *testing.T) {
			n := setupNet(t)
			finish := make(chan struct{})
			var once sync.Once
			release := func() { once.Do(func() { close(finish) }) }
			first := []byte("first")
			if contentType == "application/grpc+proto" {
				first = []byte{0, 0, 0, 0, 3, 'o', 'n', 'e'}
			}
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", contentType)
				// A known length must still capture SSE and gRPC live.
				if contentType != "application/octet-stream" {
					w.Header().Set("Content-Length", fmt.Sprint(len(first)+1))
				}
				w.Write(first)
				w.(http.Flusher).Flush()
				select {
				case <-finish:
					io.WriteString(w, "!")
				case <-r.Context().Done():
				}
			}))
			t.Cleanup(origin.Close)
			t.Cleanup(release)
			s := creationSession(t, n)
			client := proxyClient(t, s)
			t.Cleanup(client.CloseIdleConnections)
			response, err := client.Get(origin.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			got := make([]byte, len(first))
			if _, err = io.ReadFull(response.Body, got); err != nil || !bytes.Equal(got, first) {
				t.Fatal(got, err)
			}
			flows, err := n.BindingFlows(t.Context(), "w", s.BindingID)
			if err != nil || len(flows) != 1 {
				t.Fatal(flows, err)
			}
			page := awaitStream(t, n, flows[0].FlowID, 1)
			chunk := page.Chunks[0]
			if page.Lifecycle != "open" || page.Truncated || chunk.Offset != "0" || chunk.Hash != privacy.Hash(first) || !bytes.Equal(rawEvidence(t, n, chunk.EvidenceID), first) {
				t.Fatal("first chunk was deferred or changed", page)
			}
			requireStreamPublishers(t, 1)
			release()
			if tail, err := io.ReadAll(response.Body); err != nil || string(tail) != "!" {
				t.Fatal(tail, err)
			}
			flow := savedFlow(t, n, "w")
			if flow.Incomplete || flow.Lifecycle != "closed" || !bytes.Equal(rawEvidence(t, n, flow.ResponseBodyRef), append(append([]byte{}, first...), '!')) {
				t.Fatal(flow)
			}
			closeCreationSession(t, n, s)
		})
	}
}

func TestStreamCreationWebsocketDirectionsSharePublisher(t *testing.T) {
	n := setupNet(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		rw.Write(testWSFrame(0x81, []byte("first"), false))
		rw.Flush()
		io.Copy(io.Discard, rw.Reader)
	}))
	t.Cleanup(origin.Close)
	s := creationSession(t, n)
	conn, err := net.Dial("tcp", s.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(conn, "GET %s/socket HTTP/1.1\r\nHost: upstream\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", origin.URL)
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil || response.StatusCode != 101 {
		t.Fatal(response, err)
	}
	frame := testWSFrame(0x81, []byte("first"), false)
	got := make([]byte, len(frame))
	if _, err = io.ReadFull(reader, got); err != nil || !bytes.Equal(got, frame) {
		t.Fatal(got, err)
	}
	if _, err = conn.Write(testWSFrame(0x81, []byte("upload"), true)); err != nil {
		t.Fatal(err)
	}
	flows, err := n.BindingFlows(t.Context(), "w", s.BindingID)
	if err != nil || len(flows) != 1 {
		t.Fatal(flows, err)
	}
	page := awaitStream(t, n, flows[0].FlowID, 2)
	if page.Lifecycle != "open" || page.Truncated {
		t.Fatal(page)
	}
	requireStreamPublishers(t, 1)
	frames := committedFrames(t, n, flows[0].FlowID)
	if len(frames) != 2 {
		t.Fatal(frames)
	}
	byDirection := map[string]websocketFrame{}
	for _, f := range frames {
		byDirection[f.Direction] = f
	}
	if string(byDirection["request"].Payload) != "upload" || !byDirection["request"].Masked || string(byDirection["response"].Payload) != "first" || byDirection["response"].Masked {
		t.Fatal("wire directions changed", byDirection)
	}
	conn.Close()
	flow := savedFlow(t, n, "w")
	if flow.Lifecycle != "interrupted" || !flow.Incomplete || flow.StreamChunkCount != 2 {
		t.Fatal("disconnect fabricated a complete WS handshake", flow)
	}
	closeCreationSession(t, n, s)
}

type creationPausedKeys struct {
	privacy.KeyStore
	mu               sync.Mutex
	armed            bool
	reads            int
	entered, release chan struct{}
}

func (keys *creationPausedKeys) Get(name string) ([]byte, error) {
	keys.mu.Lock()
	if keys.armed {
		keys.reads++
	}
	pause := keys.armed && keys.reads == 2
	keys.mu.Unlock()
	if pause {
		close(keys.entered)
		<-keys.release
	}
	return keys.KeyStore.Get(name)
}

func TestStreamCreationSessionCloseDrainsAcceptedRealPublication(t *testing.T) {
	n := setupNet(t)
	keys := &creationPausedKeys{KeyStore: n.Privacy.Keys, entered: make(chan struct{}), release: make(chan struct{})}
	n.Privacy.Keys = keys
	var keyOnce sync.Once
	releaseKey := func() { keyOnce.Do(func() { close(keys.release) }) }
	t.Cleanup(releaseKey)
	send := make(chan struct{})
	var sendOnce sync.Once
	releaseSend := func() { sendOnce.Do(func() { close(send) }) }
	payload := bytes.Repeat([]byte("x"), contracts.NetworkStreamChunkBytes)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-send:
			w.Write(payload)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(origin.Close)
	t.Cleanup(releaseSend)
	s := creationSession(t, n)
	client := proxyClient(t, s)
	t.Cleanup(client.CloseIdleConnections)
	response, err := client.Get(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	// Receipt of these headers proves the response checkpoint is complete.
	// Only this flow's stream publication can perform the next two key reads.
	keys.mu.Lock()
	keys.armed = true
	keys.mu.Unlock()
	releaseSend()
	select {
	case <-keys.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("real stream did not reach accepted evidence encryption")
	}
	requireStreamPublishers(t, 1)
	closeDone := make(chan error, 1)
	go func() { closeDone <- n.CloseSession(context.Background(), "w", s.SessionID) }()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		wake := n.DB.Wake()
		var state Session
		if _, err := n.DB.Get(t.Context(), "network_session", s.SessionID, &state); err != nil {
			t.Fatal(err)
		}
		if state.State == "unresolved" {
			break
		}
		select {
		case <-wake:
		case err := <-closeDone:
			t.Fatal("close returned before admitted publication was released", err)
		case <-deadline.C:
			t.Fatal("close never entered the real session retirement path")
		}
	}
	select {
	case err := <-closeDone:
		t.Fatal("socket close discarded admitted publication", err)
	default:
	}
	n.captureMemory.mu.Lock()
	used := n.captureMemory.used
	n.captureMemory.mu.Unlock()
	if used < len(payload) {
		t.Fatal("accepted publication lost its memory reservation", used)
	}
	releaseKey()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-deadline.C:
		t.Fatal("released publication did not drain")
	}
	flows, err := n.BindingFlows(t.Context(), "w", s.BindingID)
	if err != nil || len(flows) != 1 {
		t.Fatal(flows, err)
	}
	page, err := n.StreamPage(t.Context(), "w", flows[0].FlowID, "", "", 100)
	if err != nil || len(page.Chunks) != 1 || !bytes.Equal(rawEvidence(t, n, page.Chunks[0].EvidenceID), payload) || page.Chunks[0].Hash != privacy.Hash(payload) {
		t.Fatal("admitted real evidence was lost during close", page, err)
	}
	closeCreationSession(t, n, s)
}
