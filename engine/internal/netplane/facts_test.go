package netplane

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func TestAttemptNetworkFactsAreBindingScopedAndKeepExactJSONKinds(t *testing.T) {
	n := setupNet(t)
	s := matchedSession(t, n, []Rule{{ID: "selected", Method: "POST", Path: "/search", Action: "mock", Status: 200, Body: `{"result":"ok"}`}})
	response, err := proxyClient(t, s).Post("http://fixture.invalid/search?q=x&q=y", "application/json", strings.NewReader(`{"id":9007199254740993,"textId":"9007199254740993","nullable":null}`))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	flow := savedFlow(t, n, "w")
	facts, err := n.AttemptFields(context.Background(), "w", s.BindingID, contracts.AttemptNetFieldsParams{FlowID: flow.FlowID, Part: "request", Paths: []string{"/id", "/textId", "/nullable", "/absent"}})
	if err != nil {
		t.Fatal(err)
	}
	if facts.Values["/id"].Json != "9007199254740993" || facts.Values["/textId"].Json != `"9007199254740993"` || !facts.Values["/nullable"].Present || facts.Values["/nullable"].Json != "null" || facts.Values["/absent"].Present {
		t.Fatal("facts rounded/coerced/made up fields", facts)
	}
	if len(facts.EvidenceRefs) < 1 {
		t.Fatal("facts detached from original evidence")
	}
	if _, err = n.AttemptFields(context.Background(), "w", "other-binding", contracts.AttemptNetFieldsParams{FlowID: flow.FlowID, Part: "request", Paths: []string{"/id"}}); err == nil || err.Error() != "NETWORK_FACT_BINDING_MISMATCH" {
		t.Fatal("foreign traffic accepted", err)
	}
	query, err := n.AttemptFields(context.Background(), "w", s.BindingID, contracts.AttemptNetFieldsParams{FlowID: flow.FlowID, Part: "query", Paths: []string{"/q/0", "/q/1"}})
	if err != nil || query.Values["/q/0"].Json != `"x"` || query.Values["/q/1"].Json != `"y"` {
		t.Fatal("query duplicates lost", query, err)
	}
}

func TestAttemptFlowFactsUseBindingIndexAndIndependentReader(t *testing.T) {
	n := setupNet(t)
	s := matchedSession(t, n, []Rule{{ID: "selected", Action: "mock", Status: 200, Body: `{}`}})
	for _, path := range []string{"/a", "/b"} {
		response, err := proxyClient(t, s).Get("http://fixture.invalid" + path)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		response.Body.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	writer, err := n.DB.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	// Holding the sole writer connection must not block a network fact query.
	rows, err := n.AttemptFlows(ctx, "w", s.BindingID, contracts.AttemptNetFlowsParams{Limit: 1})
	if err != nil || len(rows.Flows) != 1 || !rows.HasMore || rows.Complete {
		t.Fatal("read contention or falsely complete bounded result", rows, err)
	}
	filtered, err := n.AttemptFlows(ctx, "w", s.BindingID, contracts.AttemptNetFlowsParams{Host: "FIXTURE.INVALID", Path: "/b", Method: "get"})
	if err != nil || len(filtered.Flows) != 1 || !strings.HasSuffix(filtered.Flows[0].URL, "/b") || !filtered.Complete {
		t.Fatal("binding fact selection failed", filtered, err)
	}
	foreign, err := n.AttemptFlows(ctx, "w", "another-binding", contracts.AttemptNetFlowsParams{})
	if err != nil || len(foreign.Flows) != 0 {
		t.Fatal("other attempt traffic leaked", foreign, err)
	}
}

func TestAttemptFieldsKeepUpstreamAndDeliveredBodiesSeparate(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"value":"upstream","nullable":null}`)
	}))
	defer upstream.Close()
	n := setupNet(t)
	s := matchedSession(t, n, []Rule{{ID: "edit", Action: "jsonPatch", Direction: "response", JsonPatches: jsonOperations(t, `[{"op":"replace","path":"/value","value":"delivered"}]`)}})
	response, err := proxyClient(t, s).Get(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	flow := savedFlow(t, n, "w")
	for part, expected := range map[string]string{"response": `"upstream"`, "deliveredResponse": `"delivered"`} {
		facts, err := n.AttemptFields(context.Background(), "w", s.BindingID, contracts.AttemptNetFieldsParams{FlowID: flow.FlowID, Part: part, Paths: []string{"/value", "/missing/child", "/nullable/child"}})
		if err != nil || facts.Values["/value"].Json != expected || facts.Values["/missing/child"].Present || facts.Values["/nullable/child"].Present {
			t.Fatal("upstream/delivered facts confused", part, facts, err)
		}
	}
	flow.Incomplete = true
	if err = n.DB.Put(context.Background(), "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	if _, err = n.AttemptFields(context.Background(), "w", s.BindingID, contracts.AttemptNetFieldsParams{FlowID: flow.FlowID, Part: "response", Paths: []string{"/value"}}); err == nil || err.Error() != "NETWORK_FACT_INCOMPLETE" {
		t.Fatal("incomplete traffic presented as complete fact", err)
	}
}

func TestBinaryMetadataFieldsUseExplicitFrozenTypes(t *testing.T) {
	source := `syntax="proto3";package fixture;message Metadata{int64 source_id=1;string next=2;optional string absent=3;}`
	schemas, err := CompileProto(context.Background(), map[string]string{"meta.proto": source}, []string{"meta.proto"})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := schemas.FromJSON("fixture.Metadata", []byte(`{"sourceId":"9007199254740993"}`))
	if err != nil {
		t.Fatal(err)
	}
	n := setupNet(t)
	s := matchedSession(t, n, []Rule{{ID: "selected", Method: "POST", Path: "/search", Action: "mock", Status: 200, Body: "ok"}})
	req, err := http.NewRequest("POST", "http://fixture.invalid/search", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Metadata-Bin", base64.RawStdEncoding.EncodeToString(wire))
	response, err := proxyClient(t, s).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	flow := savedFlow(t, n, "w")
	facts, err := n.AttemptFields(context.Background(), "w", s.BindingID, contracts.AttemptNetFieldsParams{FlowID: flow.FlowID, Part: "requestHeaders", Header: "x-metadata-bin", MessageType: "fixture.Metadata", SchemaSources: map[string]string{"meta.proto": source}, SchemaRoots: []string{"meta.proto"}, Paths: []string{"/source_id", "/next", "/absent"}})
	if err != nil || facts.Values["/source_id"].Json != `"9007199254740993"` {
		t.Fatal("binary metadata unavailable or coerced", facts, err)
	}
	if facts.Values["/next"].Json != `""` || !facts.Values["/next"].Present || facts.Values["/absent"].Present {
		t.Fatal("protobuf defaults and optional presence confused", facts)
	}
	if err = contracts.Validate("NetworkFieldFacts", facts); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(facts)
	if strings.Contains(string(encoded), "schemaSources") {
		t.Fatal("fact result duplicated schema corpus")
	}
}
