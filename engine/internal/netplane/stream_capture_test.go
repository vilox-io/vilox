package netplane

import (
	"bufio"
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func awaitStream(t *testing.T, n *Netplane, flowID string, count int) contracts.NetworkStreamPage {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		page, err := n.StreamPage(context.Background(), "w", flowID, "", "", 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Chunks) >= count {
			return page
		}
		if time.Now().After(deadline) {
			t.Fatal("open stream did not commit payload", page)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func TestOpenHTTPStreamsCommitPayloadBeforeOriginEnds(t *testing.T) {
	for _, contentType := range []string{"text/event-stream", "application/grpc+proto", "application/octet-stream"} {
		t.Run(contentType, func(t *testing.T) {
			n := setupNet(t)
			finish := make(chan struct{})
			var once sync.Once
			release := func() { once.Do(func() { close(finish) }) }
			defer release()
			first := []byte("data: first\n\n")
			if contentType == "application/grpc+proto" {
				first = []byte{0, 0, 0, 0, 3, 'o', 'n', 'e'}
			}
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", contentType)
				w.Write(first)
				w.(http.Flusher).Flush()
				select {
				case <-finish:
				case <-r.Context().Done():
					return
				}
				w.Write([]byte("last"))
			}))
			defer origin.Close()
			session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "live", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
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
			got := make([]byte, len(first))
			if _, err = io.ReadFull(response.Body, got); err != nil || !bytes.Equal(got, first) {
				t.Fatal(got, err)
			}
			flows, err := n.BindingFlows(context.Background(), "w", session.BindingID)
			if err != nil || len(flows) != 1 {
				t.Fatal(flows, err)
			}
			page := awaitStream(t, n, flows[0].FlowID, 1)
			if page.Lifecycle != "open" || page.Truncated {
				t.Fatal("stream was falsely closed or lost bytes", page)
			}
			chunk := page.Chunks[0]
			raw, item, err := evidenceRead(t, n.Evidence, context.Background(), chunk.EvidenceID, "w", "reader", true)
			if err != nil || !bytes.Equal(raw, first) || !item.Encrypted || chunk.Hash != privacy.Hash(raw) || chunk.Size != fmt.Sprint(len(raw)) {
				t.Fatal(chunk, item, raw, err)
			}
			if _, err = n.StreamPage(context.Background(), "other", flows[0].FlowID, "", "", 10); err == nil {
				t.Fatal("foreign workspace stream exposed")
			}
			release()
			if _, err = io.Copy(io.Discard, response.Body); err != nil {
				t.Fatal(err)
			}
			closed := savedFlow(t, n, "w")
			if closed.Truncated || closed.Lifecycle != "closed" || len(closed.StreamEvidenceRefs) != int(closed.StreamChunkCount) || len(closed.StreamEvidenceRefs) < 2 {
				t.Fatal("close did not drain final batch", closed)
			}
		})
	}
}

func TestOpenStreamLargeEncodingStaysInFlowAndExchangeNotEveryChunk(t *testing.T) {
	n := setupNet(t)
	encoding := strings.Repeat("e", contracts.MaxNetworkPageBytes+1)
	finish := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(finish) }) }
	defer release()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Content-Encoding", encoding)
		w.Write([]byte("data: retained\n\n"))
		w.(http.Flusher).Flush()
		select {
		case <-finish:
		case <-r.Context().Done():
		}
	}))
	defer origin.Close()
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "long-encoding", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	client := proxyClient(t, session)
	// This connection intentionally stays open while we query committed stream
	// evidence. Its lifetime is not the generic client's five-second transfer
	// timeout; retain a bounded test context through the final drain instead.
	client.Timeout = 0
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	defer client.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	first := make([]byte, len("data: retained\n\n"))
	if _, err = io.ReadFull(response.Body, first); err != nil || string(first) != "data: retained\n\n" || response.Header.Get("Content-Encoding") != encoding {
		t.Fatal("wire traffic changed", err)
	}
	flows, err := n.BindingFlows(context.Background(), "w", session.BindingID)
	if err != nil || len(flows) != 1 {
		t.Fatal("missing actual flow", len(flows), err)
	}
	page := awaitStream(t, n, flows[0].FlowID, 1)
	encoded, err := json.Marshal(page)
	if err != nil || len(encoded) > 4096 || bytes.Contains(encoded, []byte("contentEncoding")) || page.Lifecycle != "open" {
		t.Fatal("chunk page copied giant header or changed lifecycle", len(encoded), err)
	}
	chunk := page.Chunks[0]
	raw, _, err := evidenceRead(t, n.Evidence, context.Background(), chunk.EvidenceID, "w", "reader", true)
	if err != nil || !bytes.Equal(raw, first) {
		t.Fatal("first open payload lost", err)
	}
	release()
	if _, err = io.Copy(io.Discard, response.Body); err != nil {
		t.Fatal(err)
	}
	flow := savedFlow(t, n, "w")
	if flow.ResponseContentEncoding != encoding || flow.ResponseHeaders["Content-Encoding"] != encoding || flow.Lifecycle != "closed" || flow.Truncated {
		t.Fatal("original Flow encoding changed or was lost")
	}
	raw, _, err = evidenceRead(t, n.Evidence, context.Background(), flow.ExchangeRef, "w", "reader", true)
	if err != nil || !bytes.Contains(raw, []byte(encoding)) {
		t.Fatal("original exchange encoding changed or was lost", err)
	}
	t.Logf("original encoding=%d bytes, committed chunk page=%d bytes", len(encoding), len(encoded))
}
func TestOpenWebsocketCommittedFramesKeepWireFactsAndDrainOnCancel(t *testing.T) {
	n := setupNet(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, writer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		writer.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		writer.Write(testWSFrame(0x41, []byte("compressed-fragment"), false))
		writer.Flush()
		io.Copy(io.Discard, conn)
	}))
	defer origin.Close()
	session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "live-ws", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", session.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(conn, "GET %s/ws HTTP/1.1\r\nHost: upstream\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", origin.URL)
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: "GET"})
	if err != nil || response.StatusCode != 101 {
		t.Fatal(response, err)
	}
	wire := make([]byte, 2+len("compressed-fragment"))
	if _, err = io.ReadFull(reader, wire); err != nil {
		t.Fatal(err)
	}
	requestFrame := testWSFrame(0x81, []byte("request-message"), true)
	if _, err = conn.Write(requestFrame); err != nil {
		t.Fatal(err)
	}
	flows, err := n.BindingFlows(context.Background(), "w", session.BindingID)
	if err != nil || len(flows) != 1 {
		t.Fatal(flows, err)
	}
	page := awaitStream(t, n, flows[0].FlowID, 2)
	if page.Lifecycle != "open" {
		t.Fatal(page)
	}
	frames := committedFrames(t, n, flows[0].FlowID)
	if len(frames) != 2 {
		t.Fatal(frames)
	}
	byDirection := map[string]websocketFrame{}
	for _, frame := range frames {
		byDirection[frame.Direction] = frame
	}
	if frame := byDirection["response"]; frame.Fin || !frame.RSV1 || frame.Opcode != 1 || frame.Masked || string(frame.Payload) != "compressed-fragment" {
		t.Fatal(frame)
	}
	if frame := byDirection["request"]; !frame.Fin || !frame.Masked || string(frame.Payload) != "request-message" {
		t.Fatal(frame)
	}
	conn.Close()
	closed := savedFlow(t, n, "w")
	if closed.Lifecycle != "interrupted" || !closed.Incomplete || closed.StreamChunkCount != 2 {
		t.Fatal("cancel lost committed chunks", closed)
	}
	after, err := n.StreamPage(context.Background(), "w", closed.FlowID, "", "", 100)
	if err != nil || len(after.Chunks) != 2 {
		t.Fatal(after, err)
	}
}
func TestNetworkStreamChunkQuotaIsExplicitAndReleasesBuffers(t *testing.T) {
	n := setupNet(t)
	capture := testFrameCapture(t, n, "quota-flow")
	defer capture.close()
	var flow contracts.Flow
	revision, err := n.DB.GetInWorkspace(context.Background(), "flow", "quota-flow", "w", &flow)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < contracts.MaxNetworkStreamChunks; i++ {
		flow.StreamEvidenceRefs = append(flow.StreamEvidenceRefs, fmt.Sprintf("ev_%032x", i))
	}
	flow.StreamChunkCount = int64(len(flow.StreamEvidenceRefs))
	if err = n.DB.Batch(context.Background(), []store.Doc{{Kind: "flow", ID: flow.FlowID, Workspace: "w", Value: flow, Expected: &revision}}, "test.quota", flow.FlowID, nil); err != nil {
		t.Fatal(err)
	}
	capture.stream.body("response")([]byte("pass through bytes"))
	if err = capture.stream.close(); err == nil {
		t.Fatal("quota exhausted without explicit error")
	}
	if _, err = n.DB.GetInWorkspace(context.Background(), "flow", flow.FlowID, "w", &flow); err != nil || !flow.Truncated || !flow.Incomplete {
		t.Fatal(flow, err)
	}
	n.captureMemory.mu.Lock()
	used := n.captureMemory.used
	n.captureMemory.mu.Unlock()
	if used != 0 {
		t.Fatal("failed publication leaked charged data", used)
	}
	page, err := n.StreamPage(context.Background(), "w", flow.FlowID, "", "", 100)
	if err != nil || len(page.Chunks) != 0 || !page.Truncated {
		t.Fatal(page, err)
	}
}
func persistentStreamPrivacy() *privacy.Privacy {
	keys := privacy.NewMemoryKeys()
	keys.Set("workspace/w", bytes.Repeat([]byte{23}, 32))
	return privacy.New(keys)
}
func TestNetworkCommittedStreamSurvivesProcessExit(t *testing.T) {
	if root := os.Getenv("VILOX_NETWORK_STREAM_CHILD"); root != "" {
		db, err := store.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		p := persistentStreamPrivacy()
		ev, err := evidence.New(db, p)
		if err != nil {
			t.Fatal(err)
		}
		n := New(db, ev, p)
		if err = db.Put(context.Background(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Privacy: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
		origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "before-crash")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}))
		session, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "crash-device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
		if err != nil {
			t.Fatal(err)
		}
		response, err := proxyClient(t, session).Get(origin.URL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.ReadFull(response.Body, make([]byte, len("before-crash"))); err != nil {
			t.Fatal(err)
		}
		flows, err := n.BindingFlows(context.Background(), "w", session.BindingID)
		if err != nil || len(flows) != 1 {
			t.Fatal(flows, err)
		}
		page := awaitStream(t, n, flows[0].FlowID, 1)
		ready, _ := json.Marshal(page.Chunks[0])
		if err = os.WriteFile(filepath.Join(root, "ready.json"), ready, 0600); err != nil {
			t.Fatal(err)
		}
		select {}
	}
	root := t.TempDir()
	command := exec.Command(os.Args[0], "-test.run=^TestNetworkCommittedStreamSurvivesProcessExit$", "-test.timeout=30s")
	command.Env = append(os.Environ(), "VILOX_NETWORK_STREAM_CHILD="+root)
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { command.Process.Kill(); command.Wait() }()
	var chunk contracts.NetworkStreamChunk
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw, err := os.ReadFile(filepath.Join(root, "ready.json"))
		if err == nil {
			if err = json.Unmarshal(raw, &chunk); err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child did not commit first payload")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	command.Wait()
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := persistentStreamPrivacy()
	ev, err := evidence.New(db, p)
	if err != nil {
		t.Fatal(err)
	}
	n := New(db, ev, p)
	defer n.Close()
	if err = n.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	page, err := n.StreamPage(context.Background(), "w", chunk.FlowID, "", "", 100)
	if err != nil || page.Lifecycle != "interrupted" || len(page.Chunks) != 1 || page.Chunks[0].EvidenceID != chunk.EvidenceID {
		t.Fatal(page, err)
	}
	raw, _, err := evidenceRead(t, ev, context.Background(), chunk.EvidenceID, "w", "reader", true)
	if err != nil || string(raw) != "before-crash" {
		t.Fatal(string(raw), err)
	}
}

func TestNetworkStreamOwnerAndPolicyFailuresStayExplicit(t *testing.T) {
	for _, scenario := range []string{"owner", "policy"} {
		t.Run(scenario, func(t *testing.T) {
			n := setupNet(t)
			capture := testFrameCapture(t, n, "failure-flow")
			defer capture.close()
			if scenario == "owner" {
				var binding contracts.Binding
				revision, err := n.DB.GetInWorkspace(context.Background(), "binding", capture.stream.identity.BindingID, "w", &binding)
				if err != nil {
					t.Fatal(err)
				}
				binding.OwnerID = "replacement-owner"
				if err = n.DB.Batch(context.Background(), []store.Doc{{Kind: "binding", ID: binding.BindingID, Workspace: "w", Value: binding, Expected: &revision}}, "test.owner_changed", binding.BindingID, nil); err != nil {
					t.Fatal(err)
				}
			} else {
				var workspace contracts.Workspace
				revision, err := n.DB.Get(context.Background(), "workspace", "w", &workspace)
				if err != nil {
					t.Fatal(err)
				}
				workspace.Privacy["rawRetentionDays"] = 0
				if err = n.DB.Batch(context.Background(), []store.Doc{{Kind: "workspace", ID: "w", Workspace: "w", Value: workspace, Expected: &revision}}, "test.policy_changed", "w", nil); err != nil {
					t.Fatal(err)
				}
			}
			capture.stream.body("response")([]byte("bytes continue on wire"))
			if err := capture.stream.close(); err == nil {
				t.Fatal("failed owner/policy pretended to commit")
			}
			page, err := n.StreamPage(context.Background(), "w", "failure-flow", "", "", 100)
			if err != nil || !page.Truncated || len(page.Chunks) != 0 {
				t.Fatal(page, err)
			}
			var flow contracts.Flow
			if _, err = n.DB.GetInWorkspace(context.Background(), "flow", "failure-flow", "w", &flow); err != nil || flow.Error == "" || !flow.Incomplete {
				t.Fatal(flow, err)
			}
			if scenario == "owner" && flow.Error != "stream_owner_changed" {
				t.Fatal(flow.Error)
			}
		})
	}
}

type pausedStreamKeys struct {
	privacy.KeyStore
	mu               sync.Mutex
	reads            int
	entered, release chan struct{}
}

func (k *pausedStreamKeys) Get(name string) ([]byte, error) {
	k.mu.Lock()
	k.reads++
	pause := k.reads == 2
	k.mu.Unlock()
	if pause {
		close(k.entered)
		<-k.release
	}
	return k.KeyStore.Get(name)
}
func TestNetworkStreamBoundedQueueAndCloseWaitForAcceptedPublication(t *testing.T) {
	n := setupNet(t)
	capture := testFrameCapture(t, n, "drain-flow")
	defer capture.close()
	keys := &pausedStreamKeys{KeyStore: n.Evidence.Privacy.Keys, entered: make(chan struct{}), release: make(chan struct{})}
	n.Evidence.Privacy.Keys = keys
	var once sync.Once
	release := func() { once.Do(func() { close(keys.release) }) }
	defer release()
	producer := capture.stream.body("response")
	producer(bytes.Repeat([]byte("a"), contracts.NetworkStreamChunkBytes))
	// The first Get builds the publication context. Encryption's second Get
	// happens in the existing publisher after admission, before its receipt.
	select {
	case <-keys.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("publication did not reach admitted encryption")
	}
	for i := 0; i < contracts.NetworkStreamPendingBatches+4; i++ {
		producer(bytes.Repeat([]byte("b"), contracts.NetworkStreamChunkBytes))
	}
	if len(capture.stream.input) > contracts.NetworkStreamPendingBatches {
		t.Fatal("unbounded pending channel")
	}
	finished := make(chan error, 1)
	go func() { finished <- capture.stream.close() }()
	select {
	case err := <-finished:
		t.Fatal("close released an accepted publication before its actual receipt", err)
	default:
	}
	n.captureMemory.mu.Lock()
	used := n.captureMemory.used
	n.captureMemory.mu.Unlock()
	if used <= 0 || used > 12*contracts.NetworkStreamChunkBytes {
		t.Fatal("pending memory escaped its accounting", used)
	}
	release()
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("queue overflow pretended to capture all bytes")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("accepted publications did not drain")
	}
	page, err := n.StreamPage(context.Background(), "w", "drain-flow", "", "", 100)
	if err != nil || len(page.Chunks) != 1+contracts.NetworkStreamPendingBatches || !page.Truncated {
		t.Fatal("queued evidence was abandoned", len(page.Chunks), page.Truncated, err)
	}
	n.captureMemory.mu.Lock()
	used = n.captureMemory.used
	n.captureMemory.mu.Unlock()
	if used != 0 {
		t.Fatal("drained queue leaked capture buffers", used)
	}
}

func TestNetworkStreamProvenBindingStateConflictRechecksOwnerAndCommitsOnce(t *testing.T) {
	n := setupNet(t)
	capture := testFrameCapture(t, n, "conflict-flow")
	defer capture.close()
	keys := &pausedStreamKeys{KeyStore: n.Evidence.Privacy.Keys, entered: make(chan struct{}), release: make(chan struct{})}
	n.Evidence.Privacy.Keys = keys
	var once sync.Once
	release := func() { once.Do(func() { close(keys.release) }) }
	defer release()
	capture.stream.body("response")(bytes.Repeat([]byte("x"), contracts.NetworkStreamChunkBytes))
	select {
	case <-keys.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("publication never admitted")
	}
	var binding contracts.Binding
	revision, err := n.DB.GetInWorkspace(context.Background(), "binding", capture.stream.identity.BindingID, "w", &binding)
	if err != nil {
		t.Fatal(err)
	}
	binding.State = "draining"
	if err = n.DB.Batch(context.Background(), []store.Doc{{Kind: "binding", ID: binding.BindingID, Workspace: "w", Expected: &revision, Value: binding}}, "test.draining", binding.BindingID, nil); err != nil {
		t.Fatal(err)
	}
	release()
	if err = capture.stream.close(); err != nil {
		t.Fatal("same immutable owner state transition lost payload", err)
	}
	page, err := n.StreamPage(context.Background(), "w", "conflict-flow", "", "", 100)
	if err != nil || page.Truncated || len(page.Chunks) != 1 || page.Chunks[0].Sequence != "1" {
		t.Fatal("transaction conflict duplicated or dropped bytes", page, err)
	}
	rows, err := n.DB.List(context.Background(), "evidence", "w")
	if err != nil || len(rows) != 1 {
		t.Fatal("failed conflict published orphan evidence", len(rows), err)
	}
}

func TestNetworkStreamLargeCompleteWebsocketFrameIsBoundedWithoutSplittingOrChangingTraffic(t *testing.T) {
	for _, size := range []int{2 << 20, 26 << 20} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			n := setupNet(t)
			id := "large-frame"
			capture := testFrameCapture(t, n, id)
			defer capture.close()
			payload := bytes.Repeat([]byte{0x5a}, size)
			wire := make([]byte, 10+size)
			wire[0], wire[1] = 0x42, 127
			binary.BigEndian.PutUint64(wire[2:10], uint64(size))
			copy(wire[10:], payload)
			var forwarded bytes.Buffer
			if err := n.pumpWS(&listener{workspaceID: "w"}, id, "response", &forwarded, bytes.NewReader(wire), capture); err != nil && err != io.EOF {
				t.Fatal(err)
			}
			if !bytes.Equal(forwarded.Bytes(), wire) {
				t.Fatal("capture changed forwarded wire frame")
			}
			err := capture.stream.close()
			page, pageErr := n.StreamPage(context.Background(), "w", id, "", "", 100)
			if pageErr != nil {
				t.Fatal(pageErr)
			}
			if size == 2<<20 {
				if err != nil || page.Truncated || len(page.Chunks) != 1 {
					t.Fatal(page, err)
				}
				raw, _, readErr := evidenceRead(t, n.Evidence, context.Background(), page.Chunks[0].EvidenceID, "w", "reader", true)
				if readErr != nil || len(raw) <= contracts.NetworkStreamChunkBytes || len(raw) > maxCapturedBody {
					t.Fatal(len(raw), readErr)
				}
				encoded, _ := json.Marshal(map[string]any{"base64": base64.StdEncoding.EncodeToString(raw)})
				if len(encoded) > contracts.RPCResponseBytes {
					t.Fatal("committed complete frame was not inline readable")
				}
				frames := committedFrames(t, n, id)
				if len(frames) != 1 || frames[0].Fin || !frames[0].RSV1 || frames[0].Opcode != 2 || !bytes.Equal(frames[0].Payload, payload) {
					t.Fatal("complete frame facts changed")
				}
			} else if err == nil || !page.Truncated || len(page.Chunks) != 0 {
				t.Fatal("oversized encoded frame pretended to save", page, err)
			}
		})
	}
}
