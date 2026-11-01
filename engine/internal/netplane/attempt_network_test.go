package netplane

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func networkNumber(value int64) *int64 { return &value }

func scopedAttempt(t *testing.T, n *Netplane, device, run, attempt string, rules []Rule) (Session, contracts.Binding) {
	t.Helper()
	return scopedEnvironmentAttempt(t, n, device, run, attempt, rules, contracts.NetworkEnvironment{})
}

func scopedEnvironmentAttempt(t *testing.T, n *Netplane, device, run, attempt string, rules []Rule, environment contracts.NetworkEnvironment) (Session, contracts.Binding) {
	t.Helper()
	s, err := n.Open(t.Context(), Session{WorkspaceID: "w", DeviceID: device, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{{ID: "manual", Path: "/home", Action: "mock", Status: 200, Body: "manual"}}})
	if err != nil {
		t.Fatal(err)
	}
	prepareTestRoute(t, n, s)
	if _, err := n.Borrow(t.Context(), "w", s.SessionID, device, run); err != nil {
		t.Fatal(err)
	}
	binding, err := n.ActivateRun(t.Context(), "w", device, run, s.SessionID, attempt, endpointTestClient(), "scope", rules, environment)
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range []store.Doc{
		{Kind: "run", ID: run, Workspace: "w", Value: contracts.Run{RunID: run}},
		{Kind: "attempt", ID: attempt, Workspace: "w", Value: contracts.Attempt{AttemptID: attempt, RunID: run, DeviceID: device, BindingID: binding.BindingID, Lifecycle: "running"}},
	} {
		if err := n.DB.Put(t.Context(), doc.Kind, doc.ID, doc.Workspace, doc.Value); err != nil {
			t.Fatal(err)
		}
	}
	s.Address = runAddress(t, n, binding)
	return s, binding
}

func registerMock(t *testing.T, n *Netplane, binding string, rules ...Rule) contracts.NetworkMockRegistration {
	t.Helper()
	result, err := n.RegisterAttemptMock(t.Context(), "w", binding, contracts.AttemptNetMockParams{Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func proxyText(t *testing.T, client *http.Client, path string) string {
	t.Helper()
	response, err := client.Get("http://fixture.invalid" + path)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestAttemptMockVersionsIsolationRemovalAndStateHistory(t *testing.T) {
	n := setupNet(t)
	base := []Rule{{ID: "base", Path: "/home", Action: "mock", Status: 200, Body: "base"}}
	s1, b1 := scopedAttempt(t, n, "device-one", "run-one", "attempt-one", base)
	s2, b2 := scopedAttempt(t, n, "device-two", "run-two", "attempt-two", base)
	c1, c2 := proxyClient(t, s1), proxyClient(t, s2)
	t.Cleanup(c1.CloseIdleConnections)
	t.Cleanup(c2.CloseIdleConnections)
	one := registerMock(t, n, b1.BindingID, Rule{ID: "one", Path: "/home", Action: "mock", Status: 200, Body: "one"})
	two := registerMock(t, n, b1.BindingID, Rule{ID: "two", Path: "/home", Action: "mock", Status: 200, Body: "two"})
	var group sync.WaitGroup
	for _, test := range []struct {
		client *http.Client
		want   string
	}{{c1, "two"}, {c2, "base"}} {
		group.Add(1)
		go func() {
			defer group.Done()
			if got := proxyText(t, test.client, "/home"); got != test.want {
				t.Errorf("cross-attempt rule: %q != %q", got, test.want)
			}
		}()
	}
	group.Wait()
	removed, err := n.RemoveAttemptMock(t.Context(), "w", b1.BindingID, contracts.AttemptNetUnmockParams{MockID: two.MockID})
	if err != nil || removed.Version == two.Version || proxyText(t, c1, "/home") != "one" {
		t.Fatal("remove did not reveal prior program", removed, err)
	}
	sequence := registerMock(t, n, b1.BindingID, Rule{ID: "sequence", Path: "/sequence", Action: "mock", State: &contracts.NetworkMockStateSpec{Exhaustion: "failClosed", Sequence: []contracts.NetworkMockStep{{Count: 1, Response: contracts.NetworkMockResponse{Status: 200, Body: "first"}}, {Count: 1, Response: contracts.NetworkMockResponse{Status: 200, Body: "second"}}}}})
	if got := proxyText(t, c1, "/sequence"); got != "first" {
		t.Fatal(got)
	}
	registerMock(t, n, b1.BindingID, Rule{ID: "other", Path: "/other", Action: "mock", Status: 200, Body: "other"})
	if got := proxyText(t, c1, "/sequence"); got != "second" {
		t.Fatal("unrelated registration reset sequence", got)
	}
	facts, err := n.RequestAttempt(t.Context(), "w", b1.BindingID, contracts.AttemptNetRequestParams{Match: contracts.NetworkRequestMatch{Path: "/sequence"}, Times: networkNumber(2), TimeoutMs: networkNumber(1000)})
	if err != nil || facts.Count != 2 || !facts.Complete {
		t.Fatal(facts, err)
	}
	for _, request := range facts.Requests {
		if request.Flow.RuleRevision != sequence.RuleRevision || request.Flow.RuleSnapshotID == "" || request.Flow.RulesHash == "" {
			t.Fatal("actual rule provenance absent", request.Flow)
		}
	}
	if _, err := n.RemoveAttemptMock(t.Context(), "w", b2.BindingID, contracts.AttemptNetUnmockParams{MockID: one.MockID}); err == nil {
		t.Fatal("another attempt removed the mock")
	}
	refs, snapshots, err := n.FreezeMockSnapshots(t.Context(), "w", []string{b1.BindingID})
	if err != nil || len(refs) != 5 || len(snapshots) != 5 {
		t.Fatal("dynamic rule history was lost", refs, snapshots, err)
	}
	if _, err := n.RegisterAttemptMock(t.Context(), "w", s1.BindingID, contracts.AttemptNetMockParams{Rules: base}); err == nil {
		t.Fatal("manual binding accepted attempt mutation")
	}
}

func TestAttemptRequestWaitCaptureAndCancellation(t *testing.T) {
	n := setupNet(t)
	s, b := scopedAttempt(t, n, "device", "run", "attempt", []Rule{{ID: "base", Path: "/record", Action: "mock", Status: 200, Body: "recorded"}})
	client := proxyClient(t, s)
	t.Cleanup(client.CloseIdleConnections)
	match := contracts.NetworkRequestMatch{PathRegex: "^/record$", Method: "POST", Query: map[string]string{"id": "correlation"}, Headers: map[string]string{"X-Fixture": "original"}, Body: contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/event":"click","/number":9007199254740993}`)}}
	result := make(chan contracts.NetworkRequestResult, 1)
	fail := make(chan error, 1)
	go func() {
		value, err := n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Match: match, Times: networkNumber(1), TimeoutMs: networkNumber(2000)})
		if err != nil {
			fail <- err
		} else {
			result <- value
		}
	}()
	body := `{ "event":"click", "number":9007199254740993, "extra":true }`
	request, err := http.NewRequest("POST", "http://fixture.invalid/record?id=correlation", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Fixture", "original")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	select {
	case value := <-result:
		if value.Count != 1 || !value.Complete {
			t.Fatal(value)
		}
	case err := <-fail:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("event waiter missed request")
	}
	captured, err := n.CaptureAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetCaptureParams{Match: match, TimeoutMs: networkNumber(1000)})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(captured.BodyBase64)
	if err != nil || string(raw) != body || len(captured.EvidenceRefs) != 2 || !captured.Flow.RequestComplete {
		t.Fatal("capture lost original body or refs", captured, err)
	}
	decoded, ok := captured.Decoded.(map[string]any)
	if !ok || decoded["number"] != json.Number("9007199254740993") {
		t.Fatal("capture rounded JSON", captured.Decoded)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := n.RequestAttempt(ctx, "w", b.BindingID, contracts.AttemptNetRequestParams{Times: networkNumber(1), TimeoutMs: networkNumber(2000)}); !errors.Is(err, context.Canceled) {
		t.Fatal("request signal ignored", err)
	}
	if _, err := n.CaptureAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetCaptureParams{Match: contracts.NetworkRequestMatch{Path: "/missing"}, TimeoutMs: networkNumber(0)}); err == nil {
		t.Fatal("zero-time capture waited or fabricated a request")
	}
}

func TestAttemptMockLateBodyKeepsEntrySnapshotAndCloseRevokes(t *testing.T) {
	n := setupNet(t)
	s, b := scopedAttempt(t, n, "device", "run", "attempt", []Rule{{ID: "base", Path: "/late", Action: "mock", Status: 200, Body: "base"}})
	registration := registerMock(t, n, b.BindingID, Rule{ID: "late", Path: "/late", Action: "mock", Status: 200, Body: "entry", RequestBody: &contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/value":"old"}`)}})
	reader, writer := io.Pipe()
	client := proxyClient(t, s)
	t.Cleanup(client.CloseIdleConnections)
	delivered := make(chan string, 1)
	failed := make(chan error, 1)
	go func() {
		response, err := client.Post("http://fixture.invalid/late", "application/json", reader)
		if err != nil {
			failed <- err
			return
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			failed <- err
		} else {
			delivered <- string(body)
		}
	}()
	value, err := n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Match: contracts.NetworkRequestMatch{Path: "/late"}, Times: networkNumber(1), TimeoutMs: networkNumber(1000)})
	if err != nil || value.Count != 1 {
		t.Fatal(value, err)
	}
	if _, err := n.RemoveAttemptMock(t.Context(), "w", b.BindingID, contracts.AttemptNetUnmockParams{MockID: registration.MockID}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte(`{"value":"old"}`)); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	select {
	case body := <-delivered:
		if body != "entry" {
			t.Fatal("late body saw new rule version", body)
		}
	case err := <-failed:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("late body did not settle")
	}
	if got := proxyText(t, client, "/late"); got != "base" {
		t.Fatal("removed rule still selected", got)
	}
	captured, err := n.CaptureAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetCaptureParams{Match: contracts.NetworkRequestMatch{Method: "POST", Path: "/late"}, TimeoutMs: networkNumber(1000)})
	if err != nil || captured.Flow.RuleSnapshotID != registration.Version {
		t.Fatal("late flow provenance changed", captured, err)
	}
	registerMock(t, n, b.BindingID, Rule{ID: "closing", Path: "/other", Action: "mock", Status: 200})
	if err := n.CloseAttempt(t.Context(), "w", s.SessionID, "device", "run", "attempt"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.RegisterAttemptMock(t.Context(), "w", b.BindingID, contracts.AttemptNetMockParams{Rules: []Rule{{ID: "after", Action: "mock", Status: 200}}}); err == nil {
		t.Fatal("closed attempt accepted mutation")
	}
	var head attemptRuleHead
	if _, err := n.DB.GetInWorkspace(t.Context(), "network_attempt_rule_head", b.BindingID, "w", &head); err != nil || head.ClosedAt == "" {
		t.Fatal("attempt cleanup did not revoke dynamic program", head, err)
	}
}

func TestAttemptDisconnectHTTP2KeepsSiblingStreamAndConnection(t *testing.T) {
	n := setupNet(t)
	s, b := scopedAttempt(t, n, "device", "run", "attempt", []Rule{{ID: "base", Path: "/home", Action: "mock", Status: 200, Body: "alive"}, {ID: "slow", Path: "/slow", Action: "mock", Status: 200, Body: "sibling", DelayMs: 100}})
	registerMock(t, n, b.BindingID, Rule{ID: "disconnect", PathRegex: "^/drop$", Action: "disconnect"})
	client := tunnelClient(t, n, s, true)
	get := func(path string) (*http.Response, net.Conn, error) {
		var connection net.Conn
		ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { connection = info.Conn }})
		request, err := http.NewRequestWithContext(ctx, "GET", "https://fixture.invalid"+path, nil)
		if err != nil {
			return nil, nil, err
		}
		response, err := client.Do(request)
		return response, connection, err
	}
	response, connection, err := get("/home")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.ProtoMajor != 2 {
		t.Fatal("H2 not negotiated", response.Proto)
	}
	completed := make(chan string, 1)
	failed := make(chan error, 1)
	go func() {
		response, used, err := get("/slow")
		if used != connection {
			t.Error("sibling used another connection")
		}
		if err != nil {
			failed <- err
			return
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			failed <- err
		} else {
			completed <- string(body)
		}
	}()
	if _, err := n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Match: contracts.NetworkRequestMatch{Path: "/slow"}, Times: networkNumber(1), TimeoutMs: networkNumber(1000)}); err != nil {
		t.Fatal(err)
	}
	response, used, err := get("/drop")
	if used != connection {
		t.Fatal("disconnect used another connection")
	}
	if response != nil {
		response.Body.Close()
	}
	if err == nil {
		t.Fatal("disconnect returned an HTTP response")
	}
	select {
	case body := <-completed:
		if body != "sibling" {
			t.Fatal(body)
		}
	case err := <-failed:
		t.Fatal("sibling stream was disconnected", err)
	case <-time.After(3 * time.Second):
		t.Fatal("sibling stream stalled")
	}
	response, used, err = get("/home")
	if used != connection {
		t.Fatal("H2 silently reconnected after stream reset")
	}
	if err != nil {
		t.Fatal("H2 connection was closed", err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || !bytes.Equal(body, []byte("alive")) {
		t.Fatal(string(body), err)
	}
}

func TestAttemptCaptureCompletesUploadBeforeUpstreamResponse(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		t.Run(strconv.FormatBool(chunked), func(t *testing.T) {
			uploaded, respond := make(chan struct{}), make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
					return
				}
				close(uploaded)
				<-respond
				w.Write([]byte("accepted"))
			}))
			defer upstream.Close()
			defer close(respond)
			n := setupNet(t)
			s, b := scopedAttempt(t, n, "device", "run", "attempt", nil)
			client := proxyClient(t, s)
			t.Cleanup(client.CloseIdleConnections)
			body := `{"uploaded":true}`
			var reader io.Reader = strings.NewReader(body)
			if chunked {
				reader = io.NopCloser(reader)
			}
			request, err := http.NewRequest("POST", upstream.URL+"/slow-response", reader)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", "application/json")
			go func() {
				response, err := client.Do(request)
				if err == nil {
					io.Copy(io.Discard, response.Body)
					response.Body.Close()
				}
			}()
			select {
			case <-uploaded:
			case <-time.After(3 * time.Second):
				t.Fatal("upstream did not read upload")
			}
			value, err := n.CaptureAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetCaptureParams{Match: contracts.NetworkRequestMatch{Path: "/slow-response"}, TimeoutMs: networkNumber(1000)})
			if err != nil || !value.Flow.RequestComplete || value.Flow.Lifecycle != "open" || value.BodyBase64 != base64.StdEncoding.EncodeToString([]byte(body)) {
				t.Fatal("capture waited for response or lost upload", value, err)
			}
		})
	}
}

func TestAttemptRequestPendingBodyIsNotCompleteNegative(t *testing.T) {
	n := setupNet(t)
	s, b := scopedAttempt(t, n, "device", "run", "attempt", []Rule{{ID: "mock", Path: "/pending", Action: "mock", Status: 200}})
	reader, writer := io.Pipe()
	defer writer.Close()
	client := proxyClient(t, s)
	t.Cleanup(client.CloseIdleConnections)
	done := make(chan struct{})
	go func() {
		defer close(done)
		response, err := client.Post("http://fixture.invalid/pending", "application/json", reader)
		if err == nil {
			io.Copy(io.Discard, response.Body)
			response.Body.Close()
		}
	}()
	if _, err := n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Match: contracts.NetworkRequestMatch{Path: "/pending"}, TimeoutMs: networkNumber(1000)}); err != nil {
		t.Fatal(err)
	}
	bodyMatch := contracts.NetworkRequestMatch{Path: "/pending", Body: contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/event":"wanted"}`)}}
	value, err := n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Match: bodyMatch, Times: networkNumber(0)})
	if err != nil || value.Count != 0 || value.Complete {
		t.Fatal("unfinished body proved absence", value, err)
	}
	if _, err := writer.Write([]byte(`{"event":"other"}`)); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("upload did not finish")
	}
	value, err = n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Match: bodyMatch, Times: networkNumber(0)})
	if err != nil || value.Count != 0 || !value.Complete {
		t.Fatal("complete nonmatch not recognized", value, err)
	}
}

func TestAttemptRequestActiveCancellationAndSealedMutation(t *testing.T) {
	for _, mode := range []string{"signal", "sealed", "run-cancelled", "binding-closed"} {
		t.Run(mode, func(t *testing.T) {
			n := setupNet(t)
			s, b := scopedAttempt(t, n, "device", "run", "attempt", nil)
			registered := registerMock(t, n, b.BindingID, Rule{ID: "registered", Path: "/home", Action: "mock", Status: 200})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := n.RequestAttempt(ctx, "w", b.BindingID, contracts.AttemptNetRequestParams{Match: contracts.NetworkRequestMatch{Path: "/absent"}})
				done <- err
			}()
			// A bounded facts read also proves the binding is still admitted before revocation.
			if _, err := n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Times: networkNumber(0)}); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "signal":
				cancel()
			case "sealed":
				var attempt contracts.Attempt
				if _, err := n.DB.GetInWorkspace(t.Context(), "attempt", "attempt", "w", &attempt); err != nil {
					t.Fatal(err)
				}
				attempt.SealedAt = store.Now()
				if err := n.DB.Put(t.Context(), "attempt", "attempt", "w", attempt); err != nil {
					t.Fatal(err)
				}
			case "run-cancelled":
				if err := n.DB.Put(t.Context(), "run", "run", "w", contracts.Run{RunID: "run", CancelRequested: true}); err != nil {
					t.Fatal(err)
				}
			case "binding-closed":
				if err := n.CloseAttempt(t.Context(), "w", s.SessionID, "device", "run", "attempt"); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("revocation returned successful facts")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("event waiter survived revocation")
			}
			if mode != "signal" {
				if _, err := n.RegisterAttemptMock(t.Context(), "w", b.BindingID, contracts.AttemptNetMockParams{Rules: []Rule{{ID: "after", Action: "mock", Status: 200}}}); err == nil {
					t.Fatal("revoked scope registered rules")
				}
				if _, err := n.RemoveAttemptMock(t.Context(), "w", b.BindingID, contracts.AttemptNetUnmockParams{MockID: registered.MockID}); err == nil {
					t.Fatal("revoked scope removed rules")
				}
			}
		})
	}
}

func TestAttemptRequestTimeoutPresenceAndDurationBoundary(t *testing.T) {
	n := setupNet(t)
	_, b := scopedAttempt(t, n, "device", "run", "attempt", nil)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := n.RequestAttempt(ctx, "w", b.BindingID, contracts.AttemptNetRequestParams{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("nil budget ignored caller deadline", err)
	}
	value, err := n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{TimeoutMs: networkNumber(1)})
	if err != nil || value.Count != 0 || value.ReadAt == "" {
		t.Fatal("own wait budget must return facts", value, err)
	}
	value, err = n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{TimeoutMs: networkNumber(0)})
	if err != nil || value.Count != 0 {
		t.Fatal("zero timeout is current read", value, err)
	}
	if _, err := n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Times: networkNumber(0), TimeoutMs: networkNumber(1<<63 - 1)}); err == nil {
		t.Fatal("overflowing duration accepted")
	}
}

func TestAttemptDisconnectHTTP1ClosesSocket(t *testing.T) {
	n := setupNet(t)
	s, b := scopedAttempt(t, n, "device", "run", "attempt", nil)
	registerMock(t, n, b.BindingID, Rule{ID: "drop", Path: "/drop", Action: "disconnect"})
	client := proxyClient(t, s)
	t.Cleanup(client.CloseIdleConnections)
	response, err := client.Post("http://fixture.invalid/drop", "application/octet-stream", nil)
	if response != nil {
		response.Body.Close()
	}
	if err == nil {
		t.Fatal("HTTP/1 disconnect returned a response")
	}
	value, err := n.RequestAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetRequestParams{Match: contracts.NetworkRequestMatch{Path: "/drop"}, TimeoutMs: networkNumber(1000)})
	if err != nil || value.Count != 1 {
		t.Fatal("disconnect request missing from history", value, err)
	}
}

func TestAttemptCaptureProtobufRequiresExplicitFraming(t *testing.T) {
	n := setupNet(t)
	s, b := scopedAttempt(t, n, "device", "run", "attempt", []Rule{{ID: "mock", Path: "/proto", Action: "mock", Status: 200}})
	sources := map[string]string{"fixture.proto": `syntax="proto3";package fixture;message Request{string keyword=1;int64 number=2;}`}
	roots := []string{"fixture.proto"}
	schema, err := CompileProto(t.Context(), sources, roots)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := schema.FromJSON("fixture.Request", []byte(`{"keyword":"test","number":"9007199254740993"}`))
	if err != nil {
		t.Fatal(err)
	}
	framed, err := EncodeGRPC([]GRPCMessage{{Body: wire}, {Compressed: true, Body: wire}}, "deflate")
	if err != nil {
		t.Fatal(err)
	}
	client := proxyClient(t, s)
	t.Cleanup(client.CloseIdleConnections)
	request, err := http.NewRequest("POST", "http://fixture.invalid/proto", bytes.NewReader(framed))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/grpc+proto")
	request.Header.Set("Grpc-Encoding", "deflate")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	options := contracts.AttemptNetCaptureParams{Match: contracts.NetworkRequestMatch{Path: "/proto"}, TimeoutMs: networkNumber(1000), Decode: &contracts.NetworkCaptureDecode{Format: "protobuf", MessageType: "fixture.Request", SchemaSources: sources, SchemaRoots: roots}}
	if _, err := n.CaptureAttempt(t.Context(), "w", b.BindingID, options); err == nil {
		t.Fatal("protobuf framing was guessed")
	}
	isFramed := true
	options.Decode.Framed = &isFramed
	value, err := n.CaptureAttempt(t.Context(), "w", b.BindingID, options)
	if err != nil {
		t.Fatal(err)
	}
	messages, ok := value.Decoded.([]any)
	if !ok || len(messages) != 2 {
		t.Fatal("multiple frames not decoded", value.Decoded)
	}
	for _, message := range messages {
		object, ok := message.(map[string]any)
		if !ok || object["keyword"] != "test" || object["number"] != "9007199254740993" {
			t.Fatal("decoded proto changed", message)
		}
	}
	isFramed = false
	if _, err := n.CaptureAttempt(t.Context(), "w", b.BindingID, options); err == nil {
		t.Fatal("framed bytes silently fell back to bare protobuf")
	}
}

func TestAttemptRequestBodyCompletenessIsIndependentOfResponseTruncation(t *testing.T) {
	n := setupNet(t)
	s, b := scopedAttempt(t, n, "device", "run", "attempt", []Rule{{ID: "mock", Path: "/request-body", Action: "mock", Status: 200}})
	client := proxyClient(t, s)
	t.Cleanup(client.CloseIdleConnections)
	response, err := client.Post("http://fixture.invalid/request-body", "application/json", strings.NewReader(`{"event":"wanted"}`))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	flow := savedFlow(t, n, "w")
	flow.Truncated, flow.Incomplete = true, true
	flow.Error = "response_body_capture_truncated"
	if err := n.DB.Put(t.Context(), "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	params := contracts.AttemptNetRequestParams{Match: contracts.NetworkRequestMatch{Path: "/request-body", Body: contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/event":"wanted"}`)}}, Times: networkNumber(0)}
	value, err := n.RequestAttempt(t.Context(), "w", b.BindingID, params)
	if err != nil || value.Count != 1 || !value.Complete {
		t.Fatal("response truncation invalidated full original request", value, err)
	}
	flow.RequestSize = "1000"
	if err := n.DB.Put(t.Context(), "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	value, err = n.RequestAttempt(t.Context(), "w", b.BindingID, params)
	if err != nil || value.Count != 0 || value.Complete {
		t.Fatal("partial request body proved absence", value, err)
	}
}

func TestAttemptCaptureJSONNullRetainsDecodedPresence(t *testing.T) {
	n := setupNet(t)
	s, b := scopedAttempt(t, n, "device", "run", "attempt", []Rule{{ID: "mock", Action: "mock", Status: 200}})
	client := proxyClient(t, s)
	t.Cleanup(client.CloseIdleConnections)
	response, err := client.Post("http://fixture.invalid/null", "application/json", strings.NewReader("null"))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	captured, err := n.CaptureAttempt(t.Context(), "w", b.BindingID, contracts.AttemptNetCaptureParams{Match: contracts.NetworkRequestMatch{Path: "/null"}, TimeoutMs: networkNumber(1000)})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(captured)
	if err != nil || !bytes.Contains(encoded, []byte(`"decoded":null`)) {
		t.Fatal("decoded JSON null became absent", string(encoded), err)
	}
}
