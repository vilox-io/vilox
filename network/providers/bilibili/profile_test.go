package bilibili

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	network "vela.local/network"
)

func TestFeedInjectionPreservesCursorAndRejectsOccupiedSlot(t *testing.T) {
	original := []byte(`{"data":{"items":[{"idx":9007199254740993,"title":"organic"},{"idx":2,"title":"keep"}]},"gateway":"keep"}`)
	patches := []network.PBPatch{{Op: "inject_feed_item", Path: "/data/items/0", Value: json.RawMessage(`{"idx":1,"ad_info":{"creative_id":{"__vela_exact_json_number__":"573250005689720801"}}}`)}}
	output, err := network.PatchJSONWithProfile(original, patches, New())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(output, []byte(`"idx":9007199254740993`)) || !bytes.Contains(output, []byte(`"creative_id":573250005689720801`)) || !bytes.Contains(output, []byte(`"title":"keep"`)) || !bytes.Contains(output, []byte(`"gateway":"keep"`)) {
		t.Fatalf("profile patch changed unrelated response data: %s", output)
	}
	if _, err = network.PatchJSONWithProfile(output, patches, New()); err == nil || !strings.Contains(err.Error(), "already has an ad") {
		t.Fatalf("occupied feed slot accepted: %v", err)
	}
	if _, err = network.PatchJSON(original, patches); err == nil || !strings.Contains(err.Error(), "unsupported patch operation") {
		t.Fatalf("generic network accepted a Bilibili patch: %v", err)
	}
}

func TestViewGuardRunsBeforeBilibiliPBInjection(t *testing.T) {
	file := filepath.Join(t.TempDir(), "view.proto")
	source := `syntax="proto3";package bilibili.app.viewunite.v1;import "google/protobuf/any.proto";message Request{int64 aid=1;}message AdContentDto{string creative_id=1;}message SourceContentDto{AdContentDto ad_content=1;}message Item{google.protobuf.Any source_content=1;}message Cm{repeated Item source_content_item=1;google.protobuf.Any cm_under_player=2;repeated google.protobuf.Any source_content=3;google.protobuf.Any cm_half_panel=4;}message Reply{Cm cm=1;string gateway=2;}service View{rpc View(Request)returns(Reply);}`
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	registry, err := network.LoadSchema(file)
	if err != nil {
		t.Fatal(err)
	}
	method := "/bilibili.app.viewunite.v1.View/View"
	wire, err := registry.Encode(method, json.RawMessage(`{"cm":{"sourceContentItem":[{"sourceContent":{"@type":"type.googleapis.com/bilibili.app.viewunite.v1.SourceContentDto"}}]},"gateway":"keep"}`), false)
	if err != nil {
		t.Fatal(err)
	}
	patches := []network.PBPatch{{Op: "assert_no_view_ad", Path: "/cm"}, {Op: "replace", Path: "/cm/sourceContentItem", Value: json.RawMessage(`[{"sourceContent":{"@type":"type.googleapis.com/bilibili.app.viewunite.v1.SourceContentDto","adContent":{"creativeId":"42"}}}]`)}}
	output, err := registry.PatchUnaryWithProfile(method, wire, "", patches, New())
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := registry.Decode(method, output, "", false)
	if err != nil || !bytes.Contains(decoded, []byte(`"creativeId":"42"`)) || !bytes.Contains(decoded, []byte(`"gateway":"keep"`)) {
		t.Fatalf("Bilibili View injection failed: %s %v", decoded, err)
	}
	if _, err = registry.PatchUnaryWithProfile(method, output, "", patches, New()); err == nil || !strings.Contains(err.Error(), "already has an ad") {
		t.Fatalf("existing View ad was overwritten: %v", err)
	}
	if _, err = registry.PatchUnary(method, wire, "", patches); err == nil || !strings.Contains(err.Error(), "unsupported patch operation") {
		t.Fatalf("generic network accepted a Bilibili PB guard: %v", err)
	}
}

func TestEventAcknowledgementMatchesOnlyOneProfileMarker(t *testing.T) {
	profile := New()
	rule := network.Rule{ID: "wise_ack", Host: "cm.bilibili.com", Path: "/cm/api/fees/wise", Method: "POST", Protocol: "json", Mode: "event_ack", Marker: "vela-ack-12345678", Body: json.RawMessage(`{"code":0}`), Status: 200}
	if handled, err := profile.ValidateRule(rule, nil); !handled || err != nil {
		t.Fatalf("valid event acknowledgement rejected: handled=%v err=%v", handled, err)
	}
	for _, item := range []struct {
		body    string
		matched bool
	}{
		{`{"uploads":[{"ad_cb":"vela-ack-12345678"}]}`, true},
		{`{"uploads":[{"ad_cb":"other"}]}`, false},
		{`{"uploads":[{"ad_cb":"vela-ack-12345678"},{"ad_cb":"other"}]}`, false},
	} {
		handled, matched, err := profile.MatchRule(rule, json.RawMessage(item.body))
		if err != nil || !handled || matched != item.matched {
			t.Fatalf("body %s: handled=%v matched=%v err=%v", item.body, handled, matched, err)
		}
	}
	rule.Host = "example.test"
	if _, err := profile.ValidateRule(rule, nil); err == nil {
		t.Fatal("event acknowledgement escaped the Bilibili event endpoint")
	}
}

func TestEventAcknowledgementIsInjectedThroughGenericProxy(t *testing.T) {
	ca, err := network.LoadCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	service := network.NewService(ca, New())
	proxy := httptest.NewServer(service.Proxy)
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
	rule := network.Rule{ID: "wise_ack", Host: "cm.bilibili.com", Path: "/cm/api/fees/wise", Method: "POST", Protocol: "json", Mode: "event_ack", Marker: "vela-ack-12345678", Body: json.RawMessage(`{"code":0}`), Status: 200}
	if err = service.Activate(network.Scene{ID: "event", ProfileID: "bilibili", Rules: []network.Rule{rule}}); err != nil {
		t.Fatal(err)
	}
	response, err := client.Post("http://cm.bilibili.com/cm/api/fees/wise", "application/json", strings.NewReader(`{"uploads":[{"ad_cb":"vela-ack-12345678"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || string(body) != `{"code":0}` {
		t.Fatalf("profile rule did not intercept the exact event: status=%d body=%s err=%v", response.StatusCode, body, err)
	}
	flows := service.Snapshot()["flows"].([]network.Flow)
	if len(flows) != 1 || flows[0].RuleID != rule.ID || !flows[0].RequestComplete || !flows[0].Complete {
		t.Fatalf("profile rule evidence is incomplete: %#v", flows)
	}
}
