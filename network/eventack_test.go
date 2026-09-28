package network

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestEventAckOnlyForOneExactTestMarker(t *testing.T) {
	for _, endpoint := range []string{"/cm/api/fees/wise", "/cm/api/conversion/mobile/v2"} {
		t.Run(endpoint, func(t *testing.T) { testScopedEventAck(t, endpoint) })
	}
}
func testScopedEventAck(t *testing.T, endpoint string) {
	s, client := testService(t)
	var upstreamCalls atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"code":-1}`)
	}))
	defer upstream.Close()
	s.Proxy.Tr.Proxy = nil
	s.Proxy.Tr.TLSClientConfig.InsecureSkipVerify = true // Only the local test server, never production.
	s.Proxy.Tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
	}
	marker := "mtest-ack-12345678"
	rule := Rule{ID: "wise_ack", Host: "cm.bilibili.com", Path: endpoint, Method: "POST", Protocol: "json", Mode: "event_ack", Marker: marker, Body: json.RawMessage(`{"code":0}`), Status: 200}
	if err := s.Activate(Scene{ID: "test", Rules: []Rule{rule}}); err != nil {
		t.Fatal(err)
	}
	post := func(body string) (int, string) {
		t.Helper()
		res, err := client.Post("https://cm.bilibili.com"+endpoint, "application/json", bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		wire, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, string(wire)
	}
	status, body := post(`{"uploads":[{"ad_cb":"mtest-ack-12345678","event":"show"}]}`)
	if status != 200 || body != `{"code":0}` || upstreamCalls.Load() != 0 {
		t.Fatalf("matched test event was forwarded: %d %s calls=%d", status, body, upstreamCalls.Load())
	}
	status, body = post(`{"uploads":[{"ad_cb":"other","event":"show"}]}`)
	if status != 200 || body != `{"code":-1}` || upstreamCalls.Load() != 1 {
		t.Fatalf("unrelated event was acknowledged: %d %s calls=%d", status, body, upstreamCalls.Load())
	}
	status, body = post(`{"uploads":[{"ad_cb":"mtest-ack-12345678"},{"ad_cb":"other"}]}`)
	if status != 200 || body != `{"code":-1}` || upstreamCalls.Load() != 2 {
		t.Fatalf("mixed batch was acknowledged: %d %s calls=%d", status, body, upstreamCalls.Load())
	}
	status, body = post(`{"other":"upload format"}`)
	if status != 200 || body != `{"code":-1}` || upstreamCalls.Load() != 3 {
		t.Fatalf("unknown upload format was intercepted: %d %s calls=%d", status, body, upstreamCalls.Load())
	}
	flows := s.Snapshot()["flows"].([]Flow)
	if len(flows) != 4 || flows[0].RuleID != "wise_ack" || !flows[0].RequestComplete || !flows[0].Complete || flows[1].RuleID != "" || flows[2].RuleID != "" || flows[3].RuleID != "" {
		t.Fatalf("wrong event evidence: %#v", flows)
	}
	rule.Host = "other.example"
	if err := s.Activate(Scene{ID: "bad", Rules: []Rule{rule}}); err == nil {
		t.Fatal("event ack escaped the wise endpoint")
	}
}
