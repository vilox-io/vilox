package network

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"github.com/andybalholm/brotli"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCompressedHTTPEventBatches(t *testing.T) {
	raw := []byte(`{"uploads":[{"event":"show"},{"event":"strict_show"}]}`)
	for _, enc := range []string{"gzip", "br"} {
		var b bytes.Buffer
		if enc == "gzip" {
			w := gzip.NewWriter(&b)
			w.Write(raw)
			w.Close()
		} else {
			w := brotli.NewWriter(&b)
			w.Write(raw)
			w.Close()
		}
		decoded, err := decode(nil, false, "/wise", b.Bytes(), enc, true)
		if err != nil || !bytes.Equal(decoded, raw) {
			t.Fatalf("%s: %s %v", enc, decoded, err)
		}
	}
	if _, err := decode(nil, false, "/wise", []byte("bad"), "br", true); err == nil {
		t.Fatal("invalid compression accepted")
	}
}
func TestOverlayKeepsGatewayEnvelopeAndRecordsOriginal(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Gateway", "preserved")
		io.WriteString(w, `{"code":0,"data":{"request_context":"keep","large_id":9007199254740993,"items":[{"old":true}]},"outer":"keep"}`)
	}))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	s, client := testService(t)
	if err := s.Activate(Scene{ProfileID: "generic", ID: "scene", Rules: []Rule{{ID: "feed", Host: u.Hostname(), Path: "/feed", Method: "GET", Protocol: "json", Mode: "overlay", Body: json.RawMessage(`{"data":{"items":[{"ad_info":{"card_type":3}}]}}`)}}}); err != nil {
		t.Fatal(err)
	}
	res, err := client.Get(upstream.URL + "/feed")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(body, []byte(`"request_context":"keep"`)) || !bytes.Contains(body, []byte(`9007199254740993`)) || bytes.Contains(body, []byte(`"old"`)) || res.Header.Get("X-Gateway") != "preserved" {
		t.Fatalf("bad overlay: %s", body)
	}
	flows := s.Snapshot()["flows"].([]Flow)
	if len(flows) != 1 || flows[0].RuleID != "feed" || len(flows[0].UpstreamSHA256) != 64 || !bytes.Contains(flows[0].UpstreamJSON, []byte(`"old"`)) {
		t.Fatal("original response evidence missing")
	}
}
func TestOverlayFailureDoesNotCountAsMockHit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "not json") }))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	s, client := testService(t)
	if err := s.Activate(Scene{ProfileID: "generic", ID: "scene", Rules: []Rule{{ID: "feed", Host: u.Hostname(), Path: "/feed", Method: "GET", Protocol: "json", Mode: "overlay", Body: json.RawMessage(`{}`)}}}); err != nil {
		t.Fatal(err)
	}
	res, err := client.Get(upstream.URL + "/feed")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	flows := s.Snapshot()["flows"].([]Flow)
	if res.StatusCode != 502 || flows[0].RuleID != "" || !strings.Contains(flows[0].Error, "overlay not applied") {
		t.Fatal("failed overlay claimed a hit")
	}
}
