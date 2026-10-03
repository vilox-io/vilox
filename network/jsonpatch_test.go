package network

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestFeedInjectionPreservesCurrentCursorAndOtherItems(t *testing.T) {
	current := []byte(`{"code":0,"data":{"items":[{"card_type":"organic","idx":9007199254740993},{"card_type":"organic","idx":2}],"gateway":"keep"}}`)
	patches := []PBPatch{{Op: "inject_feed_item", Path: "/data/items/0", Value: json.RawMessage(`{"card_type":"cm_v2","idx":1,"request_id":"vela-test","ad_info":{"creative_id":42,"ad_cb":"vela-test"}}`)}}
	got, err := patchJSON(current, patches)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	decoder := json.NewDecoder(bytes.NewReader(got))
	decoder.UseNumber()
	if err = decoder.Decode(&result); err != nil {
		t.Fatal(err)
	}
	data := result["data"].(map[string]any)
	items := data["items"].([]any)
	if items[0].(map[string]any)["idx"].(json.Number).String() != "9007199254740993" || items[1].(map[string]any)["card_type"] != "organic" || data["gateway"] != "keep" {
		t.Fatalf("feed sibling or cursor changed: %s", got)
	}
	if _, err = patchJSON(got, patches); err == nil {
		t.Fatal("existing ad was overwritten")
	}
	if _, err = patchJSON(got, []PBPatch{{Op: "remove", Path: "/data/items/0/ad_info"}, patches[0]}); err == nil {
		t.Fatal("removing ad before the guard bypassed the original-response check")
	}
	if _, err = patchJSON([]byte(`{"data":{"items":[{"card_type":"organic"}]}}`), patches); err == nil {
		t.Fatal("missing cursor was invented")
	}
}

func TestStoryInjectionGuardsOriginalSlotAndPreservesSiblings(t *testing.T) {
	current := []byte(`{"code":0,"data":{"items":[{"title":"organic"},{"title":"keep"}],"config":{"gateway":"keep"}}}`)
	patch := PBPatch{Op: "inject_story_item", Path: "/data/items/0", Value: json.RawMessage(`{"title":"Story ad","card_goto":"av","player_args":{"aid":42},"ad_info":{"creative_id":{"__vela_exact_json_number__":"573250005689720801"},"ad_cb":"vela-story-12345678"}}`)}
	got, err := patchJSON(current, []PBPatch{patch})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"creative_id":573250005689720801`)) || !bytes.Contains(got, []byte(`"title":"keep"`)) || !bytes.Contains(got, []byte(`"gateway":"keep"`)) || bytes.Contains(got, []byte(`"idx"`)) {
		t.Fatalf("Story injection damaged live response: %s", got)
	}
	if _, err = patchJSON(got, []PBPatch{patch}); err == nil {
		t.Fatal("existing Story ad was overwritten")
	}
	if _, err = patchJSON(got, []PBPatch{{Op: "remove", Path: "/data/items/0/ad_info"}, patch}); err == nil {
		t.Fatal("patch bypassed original-response occupancy guard")
	}
	patch.Value = json.RawMessage(`{"title":"not an ad"}`)
	if _, err = patchJSON(current, []PBPatch{patch}); err == nil {
		t.Fatal("Story fixture without ad_info was accepted")
	}
}

func TestFeedInjectionRestoresExactLargeFixtureNumbers(t *testing.T) {
	current := []byte(`{"data":{"items":[{"card_type":"organic","idx":1}]}}`)
	patch := PBPatch{Op: "inject_feed_item", Path: "/data/items/0", Value: json.RawMessage(`{"card_type":"cm_v2","ad_info":{"creative_id":{"__vela_exact_json_number__":"573250005689720801"}}}`)}
	got, err := patchJSON(current, []PBPatch{patch})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"creative_id":573250005689720801`)) {
		t.Fatalf("creative identifier was rounded: %s", got)
	}
	patch.Value = json.RawMessage(`{"card_type":"cm_v2","ad_info":{"creative_id":{"__vela_exact_json_number__":"not-a-number"}}}`)
	if _, err := patchJSON(current, []PBPatch{patch}); err == nil {
		t.Fatal("invalid exact number was accepted")
	}
}

func TestFeedPatchMatchesOnlySelectedFirstPage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"data":{"items":[{"idx":7,"card_type":"organic"}]}}`)
	}))
	defer upstream.Close()
	s, client := testService(t)
	u, _ := url.Parse(upstream.URL)
	scene := Scene{ID: "feed", Rules: []Rule{{ID: "ad", Host: u.Hostname(), Path: "/x/v2/feed/index", Method: "GET", Protocol: "json", Mode: "json_patch", QueryFields: map[string]string{"idx": "0", "pull": "true"}, Body: json.RawMessage(`{}`), Patches: []PBPatch{{Op: "inject_feed_item", Path: "/data/items/0", Value: json.RawMessage(`{"card_type":"cm_v2","ad_info":{"creative_id":42}}`)}}}}}
	if err := s.Activate(scene); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query string
		mock  bool
	}{{"?idx=0&pull=true", true}, {"?idx=1&pull=true", false}, {"?idx=0&pull=false", false}} {
		res, err := client.Get(upstream.URL + "/x/v2/feed/index" + tc.query)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || bytes.Contains(body, []byte(`"cm_v2"`)) != tc.mock {
			t.Fatalf("query %s got %d %s", tc.query, res.StatusCode, body)
		}
	}
	flows := s.Snapshot()["flows"].([]Flow)
	if len(flows) != 3 || flows[0].RuleID != "ad" || flows[1].RuleID != "" || flows[2].RuleID != "" {
		t.Fatalf("wrong mock attribution: %#v", flows)
	}
}

func TestUnsetJSONGuardIsCheckedBeforeMutation(t *testing.T) {
	raw := []byte(`{"data":{"owner":9223372036854775807,"ad":null,"other":{"keep":1}}}`)
	patches := []PBPatch{{Op: "assert_unset", Path: "/data/ad"}, {Op: "add", Path: "/data/ad", Value: json.RawMessage(`{"creative_id":9223372036854775806}`)}}
	out, err := patchJSON(raw, patches)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out, []byte(`"owner":9223372036854775807`)) || !bytes.Contains(out, []byte(`"other":{"keep":1}`)) {
		t.Fatalf("gateway changed: %s", out)
	}
	if _, err = patchJSON(out, patches); err == nil {
		t.Fatal("occupied field accepted")
	}
	if _, err = patchJSON(out, []PBPatch{{Op: "remove", Path: "/data/ad"}, {Op: "assert_unset", Path: "/data/ad"}}); err == nil {
		t.Fatal("guard ran after mutation")
	}
}

func TestHistoricalExactNumberTagRemainsReadable(t *testing.T) {
	value := map[string]any{legacyExactJSONNumberKey: "9223372036854775807"}
	restored, err := restoreExactJSONNumbers(value)
	if err != nil || restored.(json.Number).String() != "9223372036854775807" {
		t.Fatalf("historical numeric identity changed: %v %v", restored, err)
	}
	if value[legacyExactJSONNumberKey] != "9223372036854775807" {
		t.Fatal("historical input was rewritten")
	}
	if _, err = restoreExactJSONNumbers(map[string]any{legacyExactJSONNumberKey: "x"}); err == nil {
		t.Fatal("invalid historical numeric tag accepted")
	}
}
