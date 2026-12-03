package netplane

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

func mockLibraryTestNetplane(t *testing.T) (*Netplane, string) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workspace := "workspace_mock_library_test"
	if err := db.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace, Root: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	n := New(db, ev)
	t.Cleanup(func() { _ = n.Close() })
	return n, workspace
}

func mockLibraryTestDescriptor(t *testing.T) (string, string) {
	t.Helper()
	message := "mocktest.Payload"
	file := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("mock_test.proto"),
		Package: proto.String("mocktest"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("Payload"),
			Field: []*descriptorpb.FieldDescriptorProto{{
				Name:     proto.String("value"),
				JsonName: proto.String("value"),
				Number:   proto.Int32(1),
				Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
			}},
		}},
	}
	raw, err := proto.Marshal(&descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{file}})
	if err != nil {
		t.Fatal(err)
	}
	return message, base64.StdEncoding.EncodeToString(raw)
}

func mockLibraryTestResponse(id string, status int64, body string) contracts.MockResponse {
	return contracts.MockResponse{Kind: "replace", ResponseID: id, Name: id, Status: status, Headers: map[string][]string{}, Body: body, BodyKind: "json"}
}

func mockLibraryTestRule(id, name, method, host, path string, responses ...contracts.MockResponse) contracts.MockRule {
	return contracts.MockRule{RuleID: id, Name: name, Match: contracts.MockMatch{Method: method, Host: host, Path: path}, Responses: responses}
}

func TestMockLibraryRejectsDuplicateMatch(t *testing.T) {
	ctx := context.Background()
	n, workspace := mockLibraryTestNetplane(t)
	match := contracts.MockMatch{Method: http.MethodGet, Host: "example.test", Path: "/same"}
	first, err := n.SaveMockRule(ctx, workspace, "", mockLibraryTestRule("first", "first", http.MethodGet, match.Host, match.Path, mockLibraryTestResponse("", http.StatusOK, `{"ok":true}`)))
	if err != nil {
		t.Fatal(err)
	}
	if first.Library.Rules[0].Hash == "" {
		t.Fatal("saved rule has no file hash")
	}
	_, err = n.SaveMockRule(ctx, workspace, "", mockLibraryTestRule("second", "second", http.MethodGet, match.Host, match.Path, mockLibraryTestResponse("", http.StatusOK, `{"ok":true}`)))
	if err == nil || !strings.HasPrefix(err.Error(), "MOCK_RULE_DUPLICATE_MATCH") {
		t.Fatalf("duplicate match error = %v", err)
	}
}

func TestMockLibrarySceneSwitchAndDisable(t *testing.T) {
	ctx := context.Background()
	n, workspace := mockLibraryTestNetplane(t)
	rule := mockLibraryTestRule("rule", "scene-rule", http.MethodGet, "example.test", "/scene",
		mockLibraryTestResponse("one", http.StatusCreated, `{"scene":1}`),
		mockLibraryTestResponse("two", http.StatusAccepted, `{"scene":2}`),
	)
	saved, err := n.SaveMockRule(ctx, workspace, "", rule)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := n.SelectMockResponse(ctx, workspace, saved.Library.ScenesHash, "rule", stringPointer("one"))
	if err != nil {
		t.Fatal(err)
	}
	rules, err := compileActiveScene(ctx, selected.Library)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].Status != http.StatusCreated {
		t.Fatalf("first scene rules = %#v", rules)
	}
	named, err := n.compileNamedMocks(ctx, workspace, []contracts.MockSelection{{RuleName: "scene-rule", ResponseName: "two"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(named) != 1 || named[0].Status != http.StatusAccepted {
		t.Fatalf("named rules = %#v", named)
	}
	secondScene := contracts.MockScene{SceneID: "second", Name: "Second", Selections: map[string]any{"rule": "two"}}
	withScene, err := n.SaveMockScene(ctx, workspace, selected.Library.ScenesHash, secondScene)
	if err != nil {
		t.Fatal(err)
	}
	activated, err := n.ActivateMockScene(ctx, workspace, withScene.Library.ScenesHash, "second")
	if err != nil {
		t.Fatal(err)
	}
	rules, err = compileActiveScene(ctx, activated.Library)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].Status != http.StatusAccepted {
		t.Fatalf("second scene rules = %#v", rules)
	}
	disabled, err := n.SelectMockResponse(ctx, workspace, activated.Library.ScenesHash, "rule", nil)
	if err != nil {
		t.Fatal(err)
	}
	rules, err = compileActiveScene(ctx, disabled.Library)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 0 {
		t.Fatalf("disabled scene rules = %#v", rules)
	}
}

func TestMockLibraryCompilesProtobufFromCurrentDescriptor(t *testing.T) {
	ctx := context.Background()
	n, _ := mockLibraryTestNetplane(t)
	messageType, descriptor := mockLibraryTestDescriptor(t)
	n.Descriptors = mockDescriptorProvider{message: messageType, descriptor: descriptor}
	library := emptyMockLibrary()
	library.Rules = []contracts.MockRule{{
		RuleID: "current-descriptor",
		Name:   "current-descriptor",
		Match:  contracts.MockMatch{Method: http.MethodGet, Host: "example.test", Path: "/current"},
		Responses: []contracts.MockResponse{{
			Kind: "replace", ResponseID: "response", Name: "response", Status: http.StatusOK, Body: `{"value":"current"}`, BodyKind: "protobuf", MessageType: messageType,
		}},
	}}
	library.Scenes[0].Selections["current-descriptor"] = "response"
	rules, err := n.compileActiveScene(ctx, library)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].SchemaDescriptorBase64 != descriptor || rules[0].MessageType != messageType {
		t.Fatalf("rules = %#v", rules)
	}
}

type mockDescriptorProvider struct {
	message    string
	descriptor string
}

func (p mockDescriptorProvider) CurrentDescriptor(context.Context) (string, error) {
	return p.descriptor, nil
}

func (p mockDescriptorProvider) DescriptorForMessage(_ context.Context, message string) (string, error) {
	if message == p.message {
		return p.descriptor, nil
	}
	return "", nil
}

func TestMockLibraryFromFlowJSONAndProtobuf(t *testing.T) {
	ctx := context.Background()
	n, workspace := mockLibraryTestNetplane(t)
	jsonFlow := mockLibraryTestFlow(t, n, workspace, "flow-json", http.MethodGet, "https://example.test/v1/items?q=1", []byte(`{"from":"flow"}`), map[string][]string{
		"Content-Type": {"application/json"}, "Content-Length": {"14"}, "Content-Encoding": {"identity"}, "Transfer-Encoding": {"chunked"},
	}, nil, false)
	fromJSON, err := n.MockFromFlow(ctx, workspace, "", jsonFlow, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(fromJSON.Library.Rules) != 1 {
		t.Fatalf("json rules = %#v", fromJSON.Library.Rules)
	}
	jsonRule := fromJSON.Library.Rules[0]
	if jsonRule.Match.Path != "/v1/items" || len(jsonRule.Match.QueryContains) != 0 || jsonRule.Name != "items" {
		t.Fatalf("json match = %#v", jsonRule)
	}
	if len(jsonRule.Responses) != 1 || jsonRule.Responses[0].Kind != "replace" || jsonRule.Responses[0].BodyKind != "json" || jsonRule.Responses[0].Body != `{"from":"flow"}` {
		t.Fatalf("json response = %#v", jsonRule.Responses)
	}
	for _, name := range []string{"Content-Length", "Content-Encoding", "Transfer-Encoding"} {
		if _, exists := jsonRule.Responses[0].Headers[name]; exists {
			t.Fatalf("stripped header %s remains", name)
		}
	}

	messageType, schemaRef := mockLibraryTestDescriptor(t)
	seeded, err := n.SaveMockRule(ctx, workspace, "", mockLibraryTestRule("proto-rule", "grpc-rule", http.MethodPost, "example.test", "/grpc", contracts.MockResponse{
		Kind: "replace", ResponseID: "seed", Name: "seed", Status: 200, Headers: map[string][]string{"Content-Type": {"application/grpc"}},
		Body: `{"value":"seed"}`, BodyKind: "protobuf", MessageType: messageType, SchemaRef: schemaRef, Trailers: map[string][]string{"grpc-status": {"0"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	selectedSeed, err := n.SelectMockResponse(ctx, workspace, seeded.Library.ScenesHash, "proto-rule", stringPointer("seed"))
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := DescriptorSet(mustBase64(t, schemaRef))
	if err != nil {
		t.Fatal(err)
	}
	protobufBody, err := schemas.FromJSON(messageType, []byte(`{"value":"wire"}`))
	if err != nil {
		t.Fatal(err)
	}
	grpcBody, err := EncodeUnary(protobufBody, "identity")
	if err != nil {
		t.Fatal(err)
	}
	grpcFlow := mockLibraryTestFlow(t, n, workspace, "flow-grpc", http.MethodPost, "https://example.test/grpc", grpcBody, map[string][]string{
		"Content-Type": {"application/grpc"}, "Grpc-Encoding": {"identity"},
	}, map[string][]string{"grpc-status": {"0"}}, true)
	selectedRule := findMockRule(selectedSeed.Library.Rules, "proto-rule")
	fromGRPC, err := n.MockFromFlow(ctx, workspace, selectedRule.Hash, grpcFlow, "proto-rule")
	if err != nil {
		t.Fatal(err)
	}
	updated := findMockRule(fromGRPC.Library.Rules, "proto-rule")
	if len(updated.Responses) != 2 {
		t.Fatalf("protobuf responses = %#v", updated.Responses)
	}
	added := updated.Responses[1]
	if added.Kind != "replace" || added.BodyKind != "protobuf" || added.MessageType != messageType || added.SchemaRef != schemaRef || !json.Valid([]byte(added.Body)) {
		t.Fatalf("protobuf response = %#v", added)
	}
	if !strings.Contains(added.Body, "wire") {
		t.Fatalf("protobuf body = %s", added.Body)
	}
	scene, err := activeMockScene(&fromGRPC.Library)
	if err != nil {
		t.Fatal(err)
	}
	if scene.Selections["proto-rule"] != "seed" {
		t.Fatalf("selection changed to %#v", scene.Selections["proto-rule"])
	}
}

func TestMockLibraryFromFlowFieldPatch(t *testing.T) {
	ctx := context.Background()
	n, workspace := mockLibraryTestNetplane(t)
	jsonFlow := mockLibraryTestFlow(t, n, workspace, "flow-field", http.MethodGet, "https://example.test/v1/field", []byte(`{"value":"old"}`), map[string][]string{
		"Content-Type": {"application/json"},
	}, nil, false)
	created, err := n.MockFromFlowField(ctx, workspace, "", jsonFlow, "/value", json.RawMessage(`"new"`), "")
	if err != nil {
		t.Fatal(err)
	}
	rule := created.Library.Rules[0]
	if len(rule.Responses) != 1 || rule.Responses[0].Kind != "patch" || len(rule.Responses[0].JsonPatches) != 1 {
		t.Fatalf("json patch response = %#v", rule.Responses)
	}
	rules, err := compileActiveScene(ctx, created.Library)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].Action != "jsonPatch" || rules[0].JsonPatches[0].Path != "/value" {
		t.Fatalf("compiled json patch = %#v", rules)
	}

	messageType, schemaRef := mockLibraryTestDescriptor(t)
	seeded, err := n.SaveMockRule(ctx, workspace, "", mockLibraryTestRule("proto", "proto-patch", http.MethodPost, "example.test", "/proto-patch", contracts.MockResponse{
		Kind: "replace", ResponseID: "seed", Name: "seed", Status: 200, Headers: map[string][]string{"Content-Type": {"application/grpc"}},
		Body: `{"value":"seed"}`, BodyKind: "protobuf", MessageType: messageType, SchemaRef: schemaRef, Trailers: map[string][]string{"grpc-status": {"0"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	selected, err := n.SelectMockResponse(ctx, workspace, seeded.Library.ScenesHash, "proto", stringPointer("seed"))
	if err != nil {
		t.Fatal(err)
	}
	grpcBody, err := schemasFromDescriptor(t, schemaRef).FromJSON(messageType, []byte(`{"value":"wire"}`))
	if err != nil {
		t.Fatal(err)
	}
	framed, err := EncodeUnary(grpcBody, "identity")
	if err != nil {
		t.Fatal(err)
	}
	grpcFlow := mockLibraryTestFlow(t, n, workspace, "flow-field-proto", http.MethodPost, "https://example.test/proto-patch", framed, map[string][]string{
		"Content-Type": {"application/grpc"}, "Grpc-Encoding": {"identity"},
	}, map[string][]string{"grpc-status": {"0"}}, true)
	selectedRule := findMockRule(selected.Library.Rules, "proto")
	patched, err := n.MockFromFlowField(ctx, workspace, selectedRule.Hash, grpcFlow, "/value", json.RawMessage(`"patched"`), "proto")
	if err != nil {
		t.Fatal(err)
	}
	updated := findMockRule(patched.Library.Rules, "proto")
	response := updated.Responses[len(updated.Responses)-1]
	if response.Kind != "patch" || len(response.Patches) != 1 || response.MessageType != messageType || !response.Grpc {
		t.Fatalf("protobuf patch response = %#v", response)
	}
	selectedPatch, err := n.SelectMockResponse(ctx, workspace, patched.Library.ScenesHash, "proto", stringPointer(response.ResponseID))
	if err != nil {
		t.Fatal(err)
	}
	rules, err = compileActiveScene(ctx, selectedPatch.Library)
	if err != nil {
		t.Fatal(err)
	}
	var compiled *Rule
	for index := range rules {
		if rules[index].ID == "proto" {
			compiled = &rules[index]
			break
		}
	}
	if compiled == nil || compiled.Action != "patch" || compiled.MessageType != messageType || !compiled.Grpc {
		t.Fatalf("compiled protobuf patch = %#v", rules)
	}
}

func TestMockLibraryHotApplyManualAndDeferred(t *testing.T) {
	ctx := context.Background()
	n, workspace := mockLibraryTestNetplane(t)
	manual, err := n.Open(ctx, Session{WorkspaceID: workspace, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator"}, DeviceID: "device-a", Address: "127.0.0.1:0", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	borrowed, err := n.Open(ctx, Session{WorkspaceID: workspace, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator"}, DeviceID: "device-b", Address: "127.0.0.1:0", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = n.Borrow(ctx, workspace, borrowed.SessionID, "device-b", "run-test"); err != nil {
		t.Fatal(err)
	}
	rule := mockLibraryTestRule("hot", "hot-rule", http.MethodGet, "example.test", "/hot",
		mockLibraryTestResponse("one", http.StatusOK, `{"hot":1}`),
		mockLibraryTestResponse("two", http.StatusCreated, `{"hot":2}`),
	)
	saved, err := n.SaveMockRule(ctx, workspace, "", rule)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := n.SelectMockResponse(ctx, workspace, saved.Library.ScenesHash, "hot", stringPointer("one"))
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, applied := range selected.Applied {
		states[applied.SessionID] = applied.State
	}
	if states[manual.SessionID] != "applied" || states[borrowed.SessionID] != "deferred" {
		t.Fatalf("apply states = %#v", states)
	}
	second, err := n.SelectMockResponse(ctx, workspace, selected.Library.ScenesHash, "hot", stringPointer("two"))
	if err != nil {
		t.Fatal(err)
	}
	var stored contracts.NetworkSession
	if _, err = n.DB.GetInWorkspace(ctx, "network_session", manual.SessionID, workspace, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Rules) != 1 || stored.Rules[0].Status != http.StatusCreated {
		t.Fatalf("manual session rules = %#v", stored.Rules)
	}
	if _, err = n.CloseRun(ctx, workspace, borrowed.SessionID, "device-b", "run-test"); err != nil {
		t.Fatal(err)
	}
	if _, err = n.DB.GetInWorkspace(ctx, "network_session", borrowed.SessionID, workspace, &stored); err != nil {
		t.Fatal(err)
	}
	resumed, err := n.Resume(ctx, workspace, stored)
	if err != nil {
		t.Fatal(err)
	}
	if len(resumed.Rules) != 1 || resumed.Rules[0].Status != second.Library.Rules[0].Responses[1].Status {
		t.Fatalf("resumed rules = %#v", resumed.Rules)
	}
}

func TestMockLibraryCASConflict(t *testing.T) {
	ctx := context.Background()
	n, workspace := mockLibraryTestNetplane(t)
	_, err := n.SaveMockRule(ctx, workspace, "", mockLibraryTestRule("cas", "cas", http.MethodGet, "example.test", "/cas", mockLibraryTestResponse("one", http.StatusOK, `{}`)))
	if err != nil {
		t.Fatal(err)
	}
	_, err = n.SelectMockResponse(ctx, workspace, "not-the-current-file-hash", "cas", stringPointer("one"))
	if !errors.Is(err, errMockFileChanged) || err.Error() != "MOCK_FILE_CHANGED" {
		t.Fatalf("CAS error = %v", err)
	}
}

func TestMockLibraryHitCountResetsWhenSceneApplies(t *testing.T) {
	ctx := context.Background()
	n, workspace := mockLibraryTestNetplane(t)
	saved, err := n.SaveMockRule(ctx, workspace, "", mockLibraryTestRule("hits", "hits", http.MethodGet, "example.test", "/hits",
		mockLibraryTestResponse("one", http.StatusOK, `{}`),
		mockLibraryTestResponse("two", http.StatusAccepted, `{}`),
	))
	if err != nil {
		t.Fatal(err)
	}
	selected, err := n.SelectMockResponse(ctx, workspace, saved.Library.ScenesHash, "hits", stringPointer("one"))
	if err != nil {
		t.Fatal(err)
	}
	n.recordMockHit(workspace, "hits")
	library, err := n.MockLibrary(ctx, workspace)
	if err != nil {
		t.Fatal(err)
	}
	if library.Rules[0].Hits != 1 {
		t.Fatalf("hits = %d", library.Rules[0].Hits)
	}
	reset, err := n.SelectMockResponse(ctx, workspace, selected.Library.ScenesHash, "hits", stringPointer("two"))
	if err != nil {
		t.Fatal(err)
	}
	if reset.Library.Rules[0].Hits != 0 {
		t.Fatalf("reset hits = %d", reset.Library.Rules[0].Hits)
	}
}

func TestMockLibraryWatcherReappliesCurrentScene(t *testing.T) {
	ctx := context.Background()
	n, workspace := mockLibraryTestNetplane(t)
	manual, err := n.Open(ctx, Session{WorkspaceID: workspace, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "operator"}, DeviceID: "device-a", Address: "127.0.0.1:0", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := n.SaveMockRule(ctx, workspace, "", mockLibraryTestRule("watch", "watch-rule", http.MethodGet, "example.test", "/watch", mockLibraryTestResponse("one", http.StatusOK, `{"watch":1}`)))
	if err != nil {
		t.Fatal(err)
	}
	selected, err := n.SelectMockResponse(ctx, workspace, saved.Library.ScenesHash, "watch", stringPointer("one"))
	if err != nil {
		t.Fatal(err)
	}
	root, err := n.mockRoot(ctx, workspace)
	if err != nil {
		t.Fatal(err)
	}
	rulePath := filepath.Join(root, "example.test", "watch-rule.mock.json")
	raw, err := os.ReadFile(rulePath)
	if err != nil {
		t.Fatal(err)
	}
	var rule contracts.MockRule
	if err := json.Unmarshal(raw, &rule); err != nil {
		t.Fatal(err)
	}
	rule.Responses[0].Body = `{"watch":2}`
	rule.Responses[0].Status = http.StatusAccepted
	changed, _ := json.MarshalIndent(rule, "", "  ")
	if err := writeMockFile(rulePath, append(changed, '\n')); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		var stored contracts.NetworkSession
		if _, err := n.DB.GetInWorkspace(ctx, "network_session", manual.SessionID, workspace, &stored); err != nil {
			t.Fatal(err)
		}
		if len(stored.Rules) == 1 && stored.Rules[0].Status == http.StatusAccepted && stored.Rules[0].Body == `{"watch":2}` {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("watcher did not reapply rule: session=%#v selected=%#v", stored.Rules, selected.Library.Rules)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func mockLibraryTestFlow(t *testing.T, n *Netplane, workspace, flowID, method, rawURL string, body []byte, headers, trailers map[string][]string, grpc bool) string {
	t.Helper()
	ctx := context.Background()
	responseBody, releaseBody, err := n.Evidence.PutPinned(ctx, workspace, "network_response_body", body)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(releaseBody)
	trailersOnly := false
	exchange := contracts.NetworkExchange{
		Version: 1, FlowID: flowID,
		Request:           contracts.NetworkRequestMetadata{Method: method, URL: rawURL, Headers: map[string][]string{}},
		DeliveredResponse: contracts.NetworkResponseMetadata{Status: http.StatusOK, Headers: headers, Trailers: trailers, GrpcTrailersOnly: &trailersOnly},
	}
	rawExchange, _ := json.Marshal(exchange)
	exchangeItem, releaseExchange, err := n.Evidence.PutPinned(ctx, workspace, "network_exchange", rawExchange)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(releaseExchange)
	flow := contracts.Flow{
		FlowID: flowID, Method: method, URL: rawURL, Status: http.StatusOK, SessionID: "session", BindingID: "binding",
		Generation: "1", SourceLevel: "L2", At: store.Now(), Grpc: grpc,
		DeliveredResponseBodyRef: responseBody.EvidenceID, DeliveredResponseHash: responseBody.Hash, DeliveredResponseSize: responseBody.Size,
		ExchangeRef: exchangeItem.EvidenceID, RequestComplete: true, Lifecycle: "closed",
	}
	if err := n.DB.Put(ctx, "flow", flowID, workspace, flow); err != nil {
		t.Fatal(err)
	}
	return flowID
}

func schemasFromDescriptor(t *testing.T, schemaRef string) *Schemas {
	t.Helper()
	schemas, err := DescriptorSet(mustBase64(t, schemaRef))
	if err != nil {
		t.Fatal(err)
	}
	return schemas
}

func stringPointer(value string) *string {
	return &value
}

func mustBase64(t *testing.T, value string) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
