package netplane

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func matchedSession(t *testing.T, n *Netplane, rules []Rule) Session {
	t.Helper()
	revision, err := n.SaveRules(context.Background(), "w", rules)
	if err != nil {
		t.Fatal(err)
	}
	return applyState(t, n, revision, stateSession(t, n))[0]
}

func TestRequestSchemasWorkWithJSONResponseEditsAndStatefulMocks(t *testing.T) {
	for _, rule := range []Rule{
		{ID: "json-response", Action: "jsonPatch", JsonPatches: jsonOperations(t, `[{"op":"add","path":"/selected","value":true}]`)},
		{ID: "sequence", Action: "mock", State: &contracts.NetworkMockStateSpec{Exhaustion: "failClosed", Sequence: []contracts.NetworkMockStep{{Count: 1, Response: contracts.NetworkMockResponse{Status: 200, Body: "selected"}}}}},
	} {
		rule.RequestBody = &contracts.RequestBodyMatch{MessageType: "fixture.Request", Fields: json.RawMessage(`{"/keyword":"x"}`)}
		rule.SchemaSources, rule.SchemaRoots = map[string]string{"request.proto": `syntax="proto3";package fixture;message Request{string keyword=1;}`}, []string{"request.proto"}
		if err := contracts.Validate("NetworkRule", rule); err != nil {
			t.Fatal("schema rejects request-only descriptors", rule.ID, err)
		}
		plan, err := compileRulePlan(context.Background(), newCaptureMemory(64<<20, 64<<20), "w", []Rule{rule})
		if err != nil {
			t.Fatal("runtime rejects request-only descriptors", rule.ID, err)
		}
		plan.close()
	}
}

func TestRequestBodyMatchPreservesRawBodyAndExactScalarTypes(t *testing.T) {
	n := setupNet(t)
	rules := []Rule{
		{ID: "fallback", Method: "POST", Path: "/search", Action: "mock", Status: 200, Body: "fallback"},
		{ID: "selected", Method: "POST", Path: "/search", Action: "mock", Status: 200, Body: "selected", RequestBody: &contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/keyword":"x","/cursor":9007199254740993}`)}},
	}
	s := matchedSession(t, n, rules)
	client := proxyClient(t, s)
	for _, test := range []struct{ body, want string }{
		{`{ "keyword":"x", "cursor":9007199254740993 }`, "selected"},
		{`{"keyword":"other","cursor":9007199254740993}`, "fallback"},
		{`{"keyword":"x","cursor":"9007199254740993"}`, "fallback"},
	} {
		response, err := client.Post("http://fixture.invalid/search", "application/json", strings.NewReader(test.body))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || string(body) != test.want {
			t.Fatal(string(body), err)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		flows, err := n.BindingFlows(context.Background(), "w", s.BindingID)
		if err != nil {
			t.Fatal(err)
		}
		complete := len(flows) == 3
		for _, flow := range flows {
			complete = complete && flow.Lifecycle == "closed"
		}
		if complete {
			for _, flow := range flows {
				raw := string(rawEvidence(t, n, flow.RequestBodyRef))
				if !strings.Contains(raw, "9007199254740993") {
					t.Fatal("original body rounded or missing", raw)
				}
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("body-matched captures did not close", flows)
		}
		wake := n.DB.Wake()
		select {
		case <-wake:
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestBodyMatchedPassThroughForwardsTheOriginalBytesOnce(t *testing.T) {
	upstreamBody := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		upstreamBody <- string(body)
		_, _ = io.WriteString(w, "upstream")
	}))
	defer upstream.Close()
	n := setupNet(t)
	s := matchedSession(t, n, []Rule{{ID: "observe", Method: "POST", Path: "/search", Action: "pass", RequestBody: &contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/keyword":"x"}`)}}})
	raw := `{ "keyword" : "x", "untouched" : "原文" }`
	response, err := proxyClient(t, s).Post(upstream.URL+"/search", "application/json", strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if received := <-upstreamBody; received != raw {
		t.Fatal("match changed or consumed request", received)
	}
	flow := savedFlow(t, n, "w")
	if string(rawEvidence(t, n, flow.RequestBodyRef)) != raw || flow.RequestSize != strconv.Itoa(len(raw)) {
		t.Fatal("request capture was replayed into itself", flow)
	}
}

func TestGRPCRequestFieldsUseDescriptorDefaultsAndInt64StringsOverHTTP2(t *testing.T) {
	source := `syntax="proto3";package fixture;message Page{int32 page_size=1;string next=2;}message Search{string keyword=1;Page pagination=2;int64 session_id=3;map<int32,string> tags=4;}message Reply{string result=1;}`
	schemas, err := CompileProto(context.Background(), map[string]string{"search.proto": source}, []string{"search.proto"})
	if err != nil {
		t.Fatal(err)
	}
	rule := Rule{ID: "fallback", Method: "POST", Path: "/fixture.Search/Search", Action: "mock", Status: 200, Grpc: true, GrpcTrailersOnly: grpcMockShape(false), Trailers: map[string][]string{"grpc-status": {"0"}}, Headers: map[string][]string{"Content-Type": {"application/grpc+proto"}}, MessageType: "fixture.Reply", Body: `{"result":"fallback"}`, SchemaSources: map[string]string{"search.proto": source}, SchemaRoots: []string{"search.proto"}}
	selected := rule
	selected.ID = "selected"
	selected.Body = `{"result":"selected"}`
	selected.RequestBody = &contracts.RequestBodyMatch{MessageType: "fixture.Search", Fields: json.RawMessage(`{"/keyword":"x","/pagination/page_size":10,"/pagination/next":"","/session_id":"9007199254740993","/tags/1":"keep"}`)}
	n := setupNet(t)
	s := matchedSession(t, n, []Rule{rule, selected})
	client := tunnelClient(t, n, s, true)
	for _, encoding := range []string{"identity", "gzip", "deflate"} {
		payload, err := schemas.FromJSON("fixture.Search", []byte(`{"keyword":"x","pagination":{"pageSize":10},"sessionId":"9007199254740993","tags":{"1":"keep"}}`))
		if err != nil {
			t.Fatal(err)
		}
		wire, err := EncodeUnary(payload, encoding)
		if err != nil {
			t.Fatal(err)
		}
		request, err := http.NewRequest("POST", "https://rpc.fixture/fixture.Search/Search", bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/grpc+proto")
		request.Header.Set("Grpc-Encoding", encoding)
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.ProtoMajor != 2 {
			t.Fatal(response.Proto, err)
		}
		message, err := DecodeUnary(body, response.Header.Get("Grpc-Encoding"))
		if err != nil {
			t.Fatal(err)
		}
		value, err := schemas.ToJSON("fixture.Reply", message)
		if err != nil || !bytes.Contains(value, []byte("selected")) {
			t.Fatal("typed/default field did not match", string(value), err)
		}
	}
}

func TestBodyPredicateAllocatesMockSequenceOnlyAfterItMatches(t *testing.T) {
	n := setupNet(t)
	rule := sequenceRule("", "failClosed")
	rule.Method = "POST"
	rule.Path = "/search"
	rule.RequestBody = &contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/keyword":"x"}`)}
	fallback := Rule{ID: "other", Method: "POST", Path: "/search", Action: "mock", Status: 200, Body: "other"}
	s := matchedSession(t, n, []Rule{fallback, rule})
	client := proxyClient(t, s)
	for i, test := range []struct{ body, want string }{{`{"keyword":"x"}`, "first"}, {`{"keyword":"other"}`, "other"}, {`{"keyword":"x"}`, "second"}} {
		response, err := client.Post("http://fixture.invalid/search", "application/json", strings.NewReader(test.body))
		if err != nil {
			t.Fatal(i, err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || string(body) != test.want {
			t.Fatal(i, string(body), err)
		}
	}
	state, err := n.DB.MockState(context.Background(), "w", s.MockStates[0].StateRef, "")
	if err != nil || state.Generation.Allocated != "2" {
		t.Fatal("unmatched request consumed sequence state", state, err)
	}
}

func TestCancelledBodyMatchDoesNotBlockAnotherHTTP2Stream(t *testing.T) {
	n := setupNet(t)
	s := matchedSession(t, n, []Rule{
		{ID: "body", Method: "POST", Path: "/search", Action: "mock", Status: 200, Body: "selected", RequestBody: &contracts.RequestBodyMatch{Fields: json.RawMessage(`{"/keyword":"x"}`)}},
		{ID: "other", Method: "GET", Path: "/other", Action: "mock", Status: 200, Body: "other"},
	})
	client := tunnelClient(t, n, s, true)
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, "POST", "https://rpc.fixture/search", reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	done := make(chan error, 1)
	go func() {
		response, err := client.Do(request)
		if response != nil {
			response.Body.Close()
		}
		done <- err
	}()
	if _, err = io.WriteString(writer, `{"keyword":`); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		wake := n.DB.Wake()
		flows, err := n.BindingFlows(context.Background(), "w", s.BindingID)
		if err != nil {
			t.Fatal(err)
		}
		if len(flows) > 0 {
			if flows[0].Lifecycle != "open" {
				t.Fatal("incomplete request was not visible while arriving", flows)
			}
			break
		}
		select {
		case <-wake:
		case <-deadline.C:
			t.Fatal("request headers stayed invisible until body completion")
		}
	}
	cancel()
	select {
	case err = <-done:
		if err == nil {
			t.Fatal("cancelled request reported a successful response")
		}
	case <-deadline.C:
		t.Fatal("body matching did not cancel")
	}
	response, err := client.Get("https://rpc.fixture/other")
	if err != nil {
		t.Fatal("cancelled matcher affected another stream", err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.ProtoMajor != 2 || string(body) != "other" {
		t.Fatal(string(body), response.Proto, err)
	}
}
