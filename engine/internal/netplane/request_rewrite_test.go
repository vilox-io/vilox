package netplane

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

func TestRequestHeaderRuleValidation(t *testing.T) {
	base := Rule{ID: "filter", Action: "requestHeaders", Path: "/filtered", RequestHeaderOverrides: map[string][]string{"X-Fixture": {"value"}, "X-Delete": {}}}
	if err := ValidateRules(t.Context(), []Rule{base}); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Rule){
		func(r *Rule) { r.RequestHeaderOverrides = nil },
		func(r *Rule) { r.Action = "pass" },
		func(r *Rule) { r.Action, r.Status = "mock", 200 },
		func(r *Rule) { r.Body = "mixed response" },
		func(r *Rule) { r.Status = 200 },
		func(r *Rule) { r.Headers = map[string][]string{"X-Response": {"mixed"}} },
		func(r *Rule) { r.RequestHeaderOverrides = map[string][]string{"Host": {"elsewhere.invalid"}} },
		func(r *Rule) { r.RequestHeaderOverrides = map[string][]string{"Content-Length": {"99"}} },
		func(r *Rule) { r.RequestHeaderOverrides = map[string][]string{"Proxy-Authorization": {"fixture"}} },
		func(r *Rule) { r.RequestHeaderOverrides = map[string][]string{":path": {"/elsewhere"}} },
		func(r *Rule) {
			r.RequestHeaderOverrides = map[string][]string{"X-Fixture": {"one"}, "x-fixture": {"two"}}
		},
		func(r *Rule) { r.RequestHeaderOverrides = map[string][]string{"X-Fixture": {"bad\r\nheader"}} },
	} {
		rule := base
		mutate(&rule)
		if err := ValidateRules(t.Context(), []Rule{rule}); err == nil {
			t.Fatal("invalid header action accepted", rule)
		}
	}
}

func awaitHeaderRuleFlows(t *testing.T, n *Netplane, binding string, count int) []contracts.Flow {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		wake := n.DB.Wake()
		flows, err := n.BindingFlows(ctx, "w", binding)
		if err != nil {
			t.Fatal(err)
		}
		closed := len(flows) == count
		for _, flow := range flows {
			closed = closed && flow.Lifecycle == "closed"
		}
		if closed {
			return flows
		}
		select {
		case <-wake:
		case <-ctx.Done():
			t.Fatal("header rule flows did not close", flows, ctx.Err())
		}
	}
}

func TestRequestHeaderRuleActuallyForwardsOnlyWinnerAndPreservesEvidence(t *testing.T) {
	n := setupNet(t)
	var upstreamRequests atomic.Int64
	type facts struct {
		Path    string
		Headers http.Header
		Body    string
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamRequests.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(w).Encode(facts{r.URL.Path, r.Header, string(body)})
	}))
	defer upstream.Close()
	address, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	overrides := map[string][]string{"X-Rewrite": {"rule"}, "X-Multi": {"one", "two"}, "X-Remove": {}, "X-Empty": {""}}
	rules := []Rule{
		{ID: "filtered", Action: "requestHeaders", Host: address.Hostname(), Path: "/filtered", Method: "POST", RequestHeaders: map[string]string{"X-Rewrite": "incoming"}, RequestHeaderOverrides: overrides},
		{ID: "would-match-injected", Action: "mock", Status: 200, RequestHeaders: map[string]string{"X-Rewrite": "rule"}},
		{ID: "fallback", Action: "pass"},
	}
	session, binding := scopedEnvironmentAttempt(t, n, "header-device", "header-run", "header-attempt", rules, contracts.NetworkEnvironment{RequestHeaderOverrides: map[string][]string{"X-Rewrite": {"environment"}, "X-Global": {"global"}}})
	otherSession, otherBinding := scopedAttempt(t, n, "other-header-device", "other-header-run", "other-header-attempt", []Rule{{ID: "other-pass", Action: "pass"}})
	client, otherClient := proxyClient(t, session), proxyClient(t, otherSession)
	defer client.CloseIdleConnections()
	defer otherClient.CloseIdleConnections()
	// Both the compiled plan and its durable rule bytes must already be frozen.
	overrides["X-Rewrite"][0] = "changed source"
	const body = `{"id":9223372036854775807,"request":"original"}`
	send := func(client *http.Client, path string, mock bool) facts {
		t.Helper()
		r, err := http.NewRequest("POST", upstream.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Rewrite", "incoming")
		r.Header.Set("X-Multi", "incoming multi")
		r.Header.Set("X-Remove", "incoming remove")
		response, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if mock {
			value, err := io.ReadAll(response.Body)
			if err != nil || string(value) != "mock winner" || response.StatusCode != 202 {
				t.Fatal(string(value), response.StatusCode, err)
			}
			return facts{}
		}
		var result facts
		if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		if result.Body != body {
			t.Fatal("header action changed request bytes", result)
		}
		return result
	}
	matched := send(client, "/filtered", false)
	if matched.Headers.Get("X-Rewrite") != "rule" || matched.Headers.Get("X-Global") != "global" || !reflect.DeepEqual(matched.Headers.Values("X-Multi"), []string{"one", "two"}) || len(matched.Headers.Values("X-Remove")) != 0 || !reflect.DeepEqual(matched.Headers.Values("X-Empty"), []string{""}) {
		t.Fatal("specific header overrides did not reach upstream", matched)
	}
	unmatched := send(client, "/other", false)
	if unmatched.Headers.Get("X-Rewrite") != "environment" || unmatched.Headers.Get("X-Multi") != "incoming multi" || unmatched.Headers.Get("X-Remove") != "incoming remove" || len(unmatched.Headers.Values("X-Empty")) != 0 {
		t.Fatal("per-rule headers escaped the matching request", unmatched)
	}
	foreign := send(otherClient, "/filtered", false)
	if foreign.Headers.Get("X-Rewrite") != "incoming" || foreign.Headers.Get("X-Global") != "" || foreign.Headers.Get("X-Multi") != "incoming multi" {
		t.Fatal("header rule escaped its attempt", foreign)
	}
	registration := registerMock(t, n, binding.BindingID, Rule{ID: "mock-winner", Host: address.Hostname(), Path: "/filtered", Method: "POST", Query: map[string]string{"mode": "mock"}, Action: "mock", Status: 202, Body: "mock winner"})
	send(client, "/filtered?mode=mock", true)
	if upstreamRequests.Load() != 3 {
		t.Fatal("Mock winner also dispatched the header action", upstreamRequests.Load())
	}
	flows := awaitHeaderRuleFlows(t, n, binding.BindingID, 3)
	awaitHeaderRuleFlows(t, n, otherBinding.BindingID, 1)
	var mockHash string
	for _, flow := range flows {
		if flow.RequestHeaders["X-Rewrite"] != "incoming" || flow.RequestHash != digest.Hash([]byte(body)) || string(rawEvidence(t, n, flow.RequestBodyRef)) != body || flow.Incomplete || flow.Truncated {
			t.Fatal("original flow facts were changed", flow)
		}
		switch flow.RuleID {
		case "filtered", "fallback":
			want := "rule"
			if flow.RuleID == "fallback" {
				want = "environment"
			}
			if flow.ForwardedRequestHeaders["X-Rewrite"] != want || flow.ForwardedRequestHeaders["X-Global"] != "global" {
				t.Fatal("flow did not retain actual outgoing headers", flow)
			}
			exchange := decodedExchange(t, n, flow)
			if http.Header(exchange.Request.Headers).Get("X-Rewrite") != "incoming" || http.Header(exchange.ForwardedRequest.Headers).Get("X-Rewrite") != want || exchange.ForwardedRequest.Host != address.Host {
				t.Fatal("immutable exchange lost original/actual distinction", exchange)
			}
		case "mock-winner":
			mockHash = flow.RulesHash
			if len(flow.ForwardedRequestHeaders) != 0 || flow.RuleSnapshotID != registration.Version || flow.RuleRevision != registration.RuleRevision {
				t.Fatal("Mock flow fabricated a forwarded request", flow)
			}
		default:
			t.Fatal("matching read rewritten headers", flow)
		}
	}
	frozen, err := n.BindingRules(t.Context(), "w", binding.BindingID)
	if err != nil || len(frozen) != 3 || frozen[0].RequestHeaderOverrides["X-Rewrite"][0] != "rule" {
		t.Fatal("source mutation changed frozen rule bytes", frozen, err)
	}
	refs, _, err := n.FreezeMockSnapshots(t.Context(), "w", []string{binding.BindingID})
	if err != nil || len(refs) != 2 {
		t.Fatal("report could not verify original rule programs", refs, err)
	}
	versions, err := n.FreezeAttemptRuleSnapshots(t.Context(), "w", []string{binding.BindingID})
	if err != nil || len(versions) != 1 || versions[0].Version != registration.Version || versions[0].RulesHash != mockHash {
		t.Fatal("report changed the actual applied version", versions, err)
	}
	frozenFlows, mockSnapshot, frozenBinding, err := n.freezeSnapshotFlows(t.Context(), "w", binding.BindingID)
	if err != nil || len(frozenFlows) != len(flows) || frozenBinding.BindingID != binding.BindingID || frozenBinding.RuleRevision != binding.RuleRevision || mockSnapshot != nil {
		t.Fatal("report snapshot lost the captured request set", frozenFlows, mockSnapshot, frozenBinding, err)
	}
	byID := map[string]contracts.Flow{}
	for _, flow := range flows {
		byID[flow.FlowID] = flow
	}
	for _, saved := range frozenFlows {
		original := byID[saved.FlowID]
		if saved.RuleID != original.RuleID || saved.RulesHash != original.RulesHash || !reflect.DeepEqual(saved.RequestHeaders, original.RequestHeaders) || !reflect.DeepEqual(saved.ForwardedRequestHeaders, original.ForwardedRequestHeaders) {
			t.Fatal("report snapshot changed original or forwarded facts", saved, original)
		}
	}
}
