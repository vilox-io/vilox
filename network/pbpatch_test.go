package network

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func patchRegistry(t *testing.T) *Registry {
	t.Helper()
	file := filepath.Join(t.TempDir(), "patch.proto")
	source := `syntax="proto3";package patch;import "google/protobuf/any.proto";message Request{int64 aid=1;string session_id=2;}message Card{string title=1;int64 creative_id=2;optional string note=3;}message Response{int64 aid=1;google.protobuf.Any card=2;repeated Card cards=3;string gateway=4;map<int64,Card> indexed=5;}service View{rpc Get(Request)returns(Response);}`
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := LoadSchema(file)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func addUnknown(t *testing.T, framed []byte) []byte {
	t.Helper()
	value := protowire.AppendTag(append([]byte{}, framed[5:]...), 19000, protowire.VarintType)
	value = protowire.AppendVarint(value, 73)
	result := make([]byte, 5, 5+len(value))
	binary.BigEndian.PutUint32(result[1:], uint32(len(value)))
	return append(result, value...)
}
func hasUnknown(t *testing.T, framed []byte) bool {
	t.Helper()
	body := framed[5:]
	for len(body) > 0 {
		field, kind, n := protowire.ConsumeTag(body)
		if n < 0 {
			t.Fatal("bad wire tag")
		}
		body = body[n:]
		n = protowire.ConsumeFieldValue(field, kind, body)
		if n < 0 {
			t.Fatal("bad wire value")
		}
		if field == 19000 {
			return true
		}
		body = body[n:]
	}
	return false
}
func TestPBPatchPreservesUnknownGatewayAndTypedAny(t *testing.T) {
	r := patchRegistry(t)
	method := "/patch.View/Get"
	input := json.RawMessage(`{"aid":"9007199254740993","gateway":"keep","card":{"@type":"type.googleapis.com/patch.Card","title":"old","creativeId":"9007199254740995"},"cards":[{"title":"first"},{"title":"second"}],"indexed":{"9007199254740993":{"title":"mapped"}}}`)
	framed, err := r.Encode(method, input, false)
	if err != nil {
		t.Fatal(err)
	}
	framed = addUnknown(t, framed)
	patches := []PBPatch{{Op: "test", Path: "/card/title", Value: json.RawMessage(`"old"`)}, {Op: "replace", Path: "/card/title", Value: json.RawMessage(`"new"`)}, {Op: "replace", Path: "/cards/1/title", Value: json.RawMessage(`"changed"`)}, {Op: "add", Path: "/card/note", Value: json.RawMessage(`"present"`)}, {Op: "replace", Path: "/indexed/9007199254740993/title", Value: json.RawMessage(`"map changed"`)}}
	output, err := r.PatchUnary(method, framed, "", patches)
	if err != nil {
		t.Fatal(err)
	}
	if !hasUnknown(t, output) {
		t.Fatal("unknown gateway field was discarded")
	}
	decoded, err := r.Decode(method, output, "", false)
	if err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err = json.Unmarshal(decoded, &response); err != nil {
		t.Fatal(err)
	}
	card := response["card"].(map[string]any)
	if response["aid"] != "9007199254740993" || response["gateway"] != "keep" || card["title"] != "new" || card["creativeId"] != "9007199254740995" || card["note"] != "present" {
		t.Fatalf("lost or wrong field: %s", decoded)
	}
	if response["cards"].([]any)[0].(map[string]any)["title"] != "first" || response["cards"].([]any)[1].(map[string]any)["title"] != "changed" {
		t.Fatal("wrong list item was changed")
	}
	if response["indexed"].(map[string]any)["9007199254740993"].(map[string]any)["title"] != "map changed" {
		t.Fatal("wrong map entry was changed")
	}
	for _, p := range []PBPatch{{Op: "replace", Path: "/card/@type", Value: json.RawMessage(`"x"`)}, {Op: "replace", Path: "/card/missing", Value: json.RawMessage(`"x"`)}, {Op: "replace", Path: "/cards/8/title", Value: json.RawMessage(`"x"`)}, {Op: "test", Path: "/gateway", Value: json.RawMessage(`"wrong"`)}} {
		if _, e := r.PatchUnary(method, framed, "", []PBPatch{p}); e == nil {
			t.Fatalf("invalid patch accepted: %#v", p)
		}
	}
	if _, e := r.PatchUnary(method, append(framed, framed...), "", patches); e == nil {
		t.Fatal("multiple unary frames accepted")
	}
	if _, e := r.PatchUnary(method, framed, "", []PBPatch{{Op: "remove", Path: "/indexed/01"}}); e == nil {
		t.Fatal("noncanonical map key accepted")
	}
}

func TestPBPatchSelectsUniqueCurrentListItem(t *testing.T) {
	r := patchRegistry(t)
	method := "/patch.View/Get"
	input := json.RawMessage(`{"cards":[{"title":"first","creativeId":"11"},{"title":"target","creativeId":"22"}]}`)
	framed, err := r.Encode(method, input, false)
	if err != nil {
		t.Fatal(err)
	}
	patch := PBPatch{Op: "replace", Path: "/cards/0/title", Value: json.RawMessage(`"changed"`), Selector: &PBSelector{Collection: "/cards", Field: "/creativeId", Equals: json.RawMessage(`"22"`)}}
	output, err := r.PatchUnary(method, framed, "", []PBPatch{patch})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := r.Decode(method, output, "", false)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Cards []struct {
			Title string `json:"title"`
		}
	}
	if err = json.Unmarshal(decoded, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Cards) != 2 || result.Cards[0].Title != "first" || result.Cards[1].Title != "changed" {
		t.Fatalf("wrong selected item: %s", decoded)
	}
	patch.Selector.Equals = json.RawMessage(`"33"`)
	if _, err = r.PatchUnary(method, framed, "", []PBPatch{patch}); err == nil || !strings.Contains(err.Error(), "no item") {
		t.Fatalf("missing selector accepted: %v", err)
	}
	duplicate, _ := r.Encode(method, json.RawMessage(`{"cards":[{"creativeId":"22"},{"creativeId":"22"}]}`), false)
	patch.Selector.Equals = json.RawMessage(`"22"`)
	if _, err = r.PatchUnary(method, duplicate, "", []PBPatch{patch}); err == nil || !strings.Contains(err.Error(), "multiple") {
		t.Fatalf("ambiguous selector accepted: %v", err)
	}
}

func TestViewFixtureGuardSeedsAdFreeResponseAndPreservesGateway(t *testing.T) {
	file := filepath.Join(t.TempDir(), "view.proto")
	source := `syntax="proto3";package bilibili.app.viewunite.v1;import "google/protobuf/any.proto";message Request{int64 aid=1;}message AdContentDto{string creative_id=1;}message SourceContentDto{AdContentDto ad_content=1;}message Item{google.protobuf.Any source_content=1;}message Cm{repeated Item source_content_item=1;google.protobuf.Any cm_under_player=2;repeated google.protobuf.Any source_content=3;google.protobuf.Any cm_half_panel=4;string control=5;}message Reply{Cm cm=1;string gateway=2;}service View{rpc View(Request)returns(Reply);}`
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := LoadSchema(file)
	if err != nil {
		t.Fatal(err)
	}
	method := "/bilibili.app.viewunite.v1.View/View"
	input := json.RawMessage(`{"cm":{"sourceContentItem":[{"sourceContent":{"@type":"type.googleapis.com/bilibili.app.viewunite.v1.SourceContentDto"}}],"control":"keep-cm"},"gateway":"keep"}`)
	framed, err := r.Encode(method, input, false)
	if err != nil {
		t.Fatal(err)
	}
	framed = addUnknown(t, framed)
	patches := []PBPatch{{Op: "assert_no_view_ad", Path: "/cm"}, {Op: "add", Path: "/cm/sourceContentItem", Value: json.RawMessage(`[{"sourceContent":{"@type":"type.googleapis.com/bilibili.app.viewunite.v1.SourceContentDto","adContent":{"creativeId":"42"}}}]`)}}
	output, err := r.PatchUnary(method, framed, "", patches)
	if err != nil {
		t.Fatal(err)
	}
	if !hasUnknown(t, output) {
		t.Fatal("unknown gateway field lost")
	}
	decoded, err := r.Decode(method, output, "", false)
	if err != nil || !bytes.Contains(decoded, []byte(`"creativeId":"42"`)) || !bytes.Contains(decoded, []byte(`"gateway":"keep"`)) || !bytes.Contains(decoded, []byte(`"control":"keep-cm"`)) {
		t.Fatalf("fixture injection failed: %s %v", decoded, err)
	}
	withoutCM, err := r.Encode(method, json.RawMessage(`{"gateway":"keep"}`), false)
	if err != nil {
		t.Fatal(err)
	}
	seeded, err := r.PatchUnary(method, withoutCM, "", patches)
	if err != nil {
		t.Fatal(err)
	}
	if decoded, err = r.Decode(method, seeded, "", false); err != nil || !bytes.Contains(decoded, []byte(`"creativeId":"42"`)) {
		t.Fatalf("absent CM was not created: %s %v", decoded, err)
	}
	if _, err = r.PatchUnary(method, output, "", patches); err == nil || !strings.Contains(err.Error(), "already has an ad") {
		t.Fatalf("existing ad was overwritten: %v", err)
	}
	if _, err = r.PatchUnary(method, output, "", []PBPatch{{Op: "remove", Path: "/cm/sourceContentItem"}, patches[0], patches[1]}); err == nil {
		t.Fatal("removing ad before the guard bypassed the original-response check")
	}
	occupied, err := r.Encode(method, json.RawMessage(`{"cm":{"cmUnderPlayer":{"@type":"type.googleapis.com/bilibili.app.viewunite.v1.SourceContentDto"}}}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.PatchUnary(method, occupied, "", patches); err == nil || !strings.Contains(err.Error(), "cmUnderPlayer") {
		t.Fatalf("native card was overwritten: %v", err)
	}
}

func TestPBRequestIdentityAndProxyPatch(t *testing.T) {
	r := patchRegistry(t)
	method := "/patch.View/Get"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "grpc-status")
		body, _ := r.Encode(method, json.RawMessage(`{"gateway":"upstream","card":{"@type":"type.googleapis.com/patch.Card","title":"old"}}`), false)
		w.Write(addUnknown(t, body))
		w.Header().Set("grpc-status", "0")
	}))
	defer upstream.Close()
	s, client := testService(t)
	s.Registry = r
	u, _ := url.Parse(upstream.URL)
	scene := Scene{ID: "typed", Rules: []Rule{{ID: "selected", Host: u.Hostname(), Path: method, Method: "POST", Protocol: "grpc", Mode: "pb_patch", SchemaHash: r.Hash, RequestFields: map[string]json.RawMessage{"/aid": json.RawMessage(`"42"`)}, Patches: []PBPatch{{Op: "replace", Path: "/card/title", Value: json.RawMessage(`"selected"`)}}}}}
	if err := s.Activate(scene); err != nil {
		t.Fatal(err)
	}
	badIdentity := scene
	badIdentity.Rules = append([]Rule{}, scene.Rules...)
	badIdentity.Rules[0].RequestFields = map[string]json.RawMessage{"/aid": json.RawMessage(`42`)}
	if err := s.Activate(badIdentity); err == nil || !strings.Contains(err.Error(), "64-bit") {
		t.Fatalf("noncanonical int64 request identity accepted: %v", err)
	}
	send := func(aid string) ([]byte, int) {
		reqBody, _ := r.Encode(method, json.RawMessage(`{"aid":"`+aid+`"}`), true)
		req, _ := http.NewRequest("POST", upstream.URL+method, bytes.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/grpc")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return body, res.StatusCode
	}
	got, status := send("42")
	if status != 200 || !hasUnknown(t, got) {
		t.Fatalf("patched response %d lost unknown", status)
	}
	decoded, err := r.Decode(method, got, "", false)
	if err != nil || !bytes.Contains(decoded, []byte(`"title":"selected"`)) {
		t.Fatalf("patch failed: %s %v", decoded, err)
	}
	got, status = send("43")
	if status != 200 {
		t.Fatalf("unmatched response %d", status)
	}
	decoded, err = r.Decode(method, got, "", false)
	if err != nil || !bytes.Contains(decoded, []byte(`"title":"old"`)) {
		t.Fatalf("unmatched request was patched: %s %v", decoded, err)
	}
	flows := s.Snapshot()["flows"].([]Flow)
	if len(flows) != 2 || flows[0].RuleID != "selected" || flows[1].RuleID != "" || flows[0].UpstreamSHA256 == "" || len(flows[0].AppliedPatches) != 1 {
		t.Fatalf("wrong provenance: %#v", flows)
	}
	conflict := scene
	conflict.Rules = append(append([]Rule{}, scene.Rules...), scene.Rules[0])
	conflict.Rules[1].ID = "conflict"
	conflict.Rules[1].RequestFields = map[string]json.RawMessage{"/sessionId": json.RawMessage(`"x"`)}
	if err := s.Activate(conflict); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("overlapping request rules accepted: %v", err)
	}
	conflict.Rules[1].RequestFields = map[string]json.RawMessage{"/aid": json.RawMessage(`"43"`)}
	if err := s.Activate(conflict); err != nil {
		t.Fatalf("disjoint identities refused: %v", err)
	}
	failed := scene
	failed.Rules = append([]Rule{}, scene.Rules...)
	failed.Rules[0].Patches = []PBPatch{{Op: "test", Path: "/gateway", Value: json.RawMessage(`"wrong"`)}}
	if err := s.Activate(failed); err != nil {
		t.Fatal(err)
	}
	_, status = send("42")
	if status != http.StatusBadGateway {
		t.Fatalf("failed patch returned %d instead of 502", status)
	}
	flows = s.Snapshot()["flows"].([]Flow)
	if len(flows) != 1 || flows[0].RuleID != "" || !strings.Contains(flows[0].Error, "PB patch not applied") || flows[0].UpstreamSHA256 == "" || len(flows[0].UpstreamBytes) == 0 || len(flows[0].AppliedPatches) != 0 {
		t.Fatalf("failed patch counted as hit: %#v", flows)
	}
	skipped := scene
	skipped.Rules = append([]Rule{}, scene.Rules...)
	skipped.Rules[0].Patches = []PBPatch{{Op: "replace", Path: "/cards/0/title", Value: json.RawMessage(`"new"`), Selector: &PBSelector{Collection: "/cards", Field: "/creativeId", Equals: json.RawMessage(`"999"`)}}}
	if err := s.Activate(skipped); err != nil {
		t.Fatal(err)
	}
	got, status = send("42")
	if status != http.StatusOK {
		t.Fatalf("missing ad should keep upstream response: %d", status)
	}
	decoded, err = r.Decode(method, got, "", false)
	if err != nil || !bytes.Contains(decoded, []byte(`"gateway":"upstream"`)) {
		t.Fatalf("upstream body not preserved: %s %v", decoded, err)
	}
	flows = s.Snapshot()["flows"].([]Flow)
	if len(flows) != 1 || flows[0].RuleID != "" || flows[0].PatchSkipped == "" || flows[0].UpstreamSHA256 == "" {
		t.Fatalf("skipped selector counted as hit: %#v", flows)
	}
}

func TestUnsetGuardPreservesUnknownFieldsAndRejectsPresence(t *testing.T) {
	r := patchRegistry(t)
	method := "/patch.View/Get"
	empty, err := r.Encode(method, json.RawMessage(`{"aid":"9223372036854775807","gateway":"keep"}`), false)
	if err != nil {
		t.Fatal(err)
	}
	empty = addUnknown(t, empty)
	patches := []PBPatch{{Op: "assert_unset", Path: "/card"}, {Op: "add", Path: "/card", Value: json.RawMessage(`{"@type":"type.googleapis.com/patch.Card","title":"ad","creativeId":"9223372036854775806"}`)}}
	out, err := r.PatchUnary(method, empty, "", patches)
	if err != nil {
		t.Fatal(err)
	}
	if !hasUnknown(t, out) {
		t.Fatal("unknown gateway field lost")
	}
	decoded, err := r.Decode(method, out, "", false)
	if err != nil || !bytes.Contains(decoded, []byte("keep")) || !bytes.Contains(decoded, []byte("9223372036854775807")) {
		t.Fatalf("gateway changed: %s %v", decoded, err)
	}
	if _, err = r.PatchUnary(method, out, "", patches); err == nil {
		t.Fatal("overwrote occupied Any")
	}
	for _, path := range []string{"/aid", "/missing", "/card/missing", "/cards/0/note"} {
		if _, err = r.PatchUnary(method, empty, "", []PBPatch{{Op: "assert_unset", Path: path}}); err == nil {
			t.Fatalf("accepted unprovable path %s", path)
		}
	}
	absentNote, err := r.PatchUnary(method, out, "", []PBPatch{{Op: "assert_unset", Path: "/card/note"}, {Op: "add", Path: "/card/note", Value: json.RawMessage(`""`)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.PatchUnary(method, absentNote, "", []PBPatch{{Op: "assert_unset", Path: "/card/note"}}); err == nil {
		t.Fatal("explicit empty optional scalar treated absent")
	}
}

func TestPlacementPinnedDescriptor(t *testing.T) {
	file := os.Getenv("MTEST_PLACEMENT_DESCRIPTOR")
	if file == "" {
		t.Skip("explicit local descriptor snapshot required")
	}
	r, err := LoadSchema(file)
	if err != nil {
		t.Fatal(err)
	}
	ad := json.RawMessage(`{"list":[{"sourceContent":{"@type":"type.googleapis.com/bilibili.ad.v1.SourceContentDto","sourceId":1,"resourceId":2,"requestId":"mtest-local-12345678","adContent":{"creativeId":"9223372036854775807","cardType":706,"adCb":"mtest-local-12345678"}}}]}`)
	for _, end := range []bool{false, true} {
		method := "/bilibili.app.viewunite.v1.View/PlayPause"
		body := json.RawMessage(`{"bar":{}}`)
		prefix := ""
		if end {
			method = "/bilibili.app.viewunite.v1.View/ViewEndPage"
			body = json.RawMessage(`{"relates":[]}`)
			prefix = "/half"
		}
		wire, err := r.Encode(method, body, false)
		if err != nil {
			t.Fatal(err)
		}
		wire = addUnknown(t, wire)
		patches := []PBPatch{{Op: "assert_unset", Path: prefix + "/ads/list"}, {Op: "add", Path: prefix + "/ads", Value: ad}, {Op: "add", Path: prefix + "/type", Value: json.RawMessage(`"PAUSE_TYPE_ADS"`)}}
		if end {
			patches = append(patches, PBPatch{Op: "add", Path: "/type", Value: json.RawMessage(`"END_CM_HALF"`)})
		}
		result, err := r.PatchUnary(method, wire, "", patches)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		if !hasUnknown(t, result) {
			t.Fatal("lost unknown gateway field")
		}
		decoded, err := r.Decode(method, result, "", false)
		if err != nil || !bytes.Contains(decoded, []byte("9223372036854775807")) {
			t.Fatalf("bad source identity: %s %v", decoded, err)
		}
		if _, err = r.PatchUnary(method, result, "", patches); err == nil {
			t.Fatal("occupied live ad accepted")
		}
	}
}
