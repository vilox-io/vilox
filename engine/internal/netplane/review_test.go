package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

func TestReviewAdmissionIsBoundedAndPeriodicCollectionReleasesExpiredDrafts(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	var group sync.WaitGroup
	results := make(chan error, maxWorkspaceReviews+8)
	for i := 0; i < cap(results); i++ {
		group.Add(1)
		go func() { defer group.Done(); _, err := n.Review(ctx, "w", "actor", []Rule{}, nil); results <- err }()
	}
	group.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		} else if err.Error() != "NETWORK_REVIEW_BUDGET" {
			t.Fatal(err)
		}
	}
	if accepted != maxWorkspaceReviews {
		t.Fatal("draft admission raced past bound", accepted)
	}
	rows, err := n.DB.List(ctx, "network_review", "w")
	if err != nil || len(rows) != accepted {
		t.Fatal(len(rows), err)
	}
	if err := n.CollectReviews(ctx, "w", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	rows, err = n.DB.List(ctx, "network_review", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal("expired draft records retained", len(rows), err)
	}
	if _, err := n.Review(ctx, "w", "actor", []Rule{}, nil); err != nil {
		t.Fatal("expired drafts still consume budget", err)
	}
}

func reviewSample(t *testing.T, n *Netplane) contracts.Flow {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("original")) }))
	t.Cleanup(upstream.Close)
	s, err := n.Open(context.Background(), Session{WorkspaceID: "w", DeviceID: "sample-device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	proxy, _ := url.Parse("http://" + s.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	t.Cleanup(transport.CloseIdleConnections)
	response, err := (&http.Client{Transport: transport}).Get(upstream.URL + "/items?q=hello")
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	flows, err := n.BindingFlows(context.Background(), "w", s.BindingID)
	if err != nil || len(flows) != 1 || flows[0].Lifecycle != "closed" {
		t.Fatal(flows, err)
	}
	return flows[0]
}

func TestRuleReviewReplaysActualMatchingWithoutChangingAnySession(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	flow := reviewSample(t, n)
	rules := []Rule{{ID: "broad", Action: "pass"}, {ID: "narrow", Method: "GET", Path: "/items", Query: map[string]string{"q": "hello"}, Action: "mock", Status: 200, Body: "mocked"}}
	before, _ := n.Sessions(ctx, "w")
	beforeJSON, _ := json.Marshal(before)
	review, err := n.Review(ctx, "w", "reviewer", rules, []string{flow.FlowID})
	if err != nil {
		t.Fatal(err)
	}
	if len(review.Samples) != 1 || review.Samples[0].RuleID != "narrow" || review.Samples[0].Action != "mock" || review.RulesHash != rulesHash(rules) {
		t.Fatal(review)
	}
	if err := contracts.Validate("NetworkReview", review); err != nil {
		t.Fatal(err)
	}
	after, _ := n.Sessions(ctx, "w")
	afterJSON, _ := json.Marshal(after)
	if string(beforeJSON) != string(afterJSON) {
		t.Fatal("review altered capture/bindings")
	}
	losses := map[string]bool{}
	for _, loss := range review.Losses {
		losses[loss.Code] = true
	}
	for _, code := range []string{"QUERY_MATCHES_FIRST_VALUE", "BROAD_REQUEST_MATCH", "REQUEST_BODY_SCHEME_PORT_NOT_MATCHED", "STATIC_RESPONSE_NOT_TIMING_REPLAY"} {
		if !losses[code] {
			t.Fatal("unreported matcher limitation", code)
		}
	}
	rules[1].Body = "caller mutated after review"
	target, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: "target", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := n.ApplyReview(ctx, "w", "reviewer", review.ReviewID, []string{target.SessionID}, map[string]string{target.SessionID: target.Generation})
	if err != nil || result["state"] != "applied" {
		t.Fatal(result, err)
	}
	var updated Session
	_, err = n.DB.Get(ctx, "network_session", target.SessionID, &updated)
	if err != nil || updated.Rules[1].Body != "mocked" {
		t.Fatal("review snapshot not immutable", updated, err)
	}
}

func TestRuleReviewApplyRejectsForeignExpiredTamperedAndStaleTargets(t *testing.T) {
	for _, mode := range []string{"actor", "workspace", "expiry", "schema", "rules", "generation"} {
		t.Run(mode, func(t *testing.T) {
			n := setupNet(t)
			ctx := context.Background()
			s := openMock(t, n, "original")
			r, err := n.Review(ctx, "w", "actor", []Rule{{ID: "replacement", Action: "mock", Status: 200, Body: "replacement"}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			workspace, actor, generation := "w", "actor", s.Generation
			var record reviewRecord
			_, _ = n.DB.Get(ctx, "network_review", r.ReviewID, &record)
			switch mode {
			case "actor":
				actor = "other"
			case "workspace":
				workspace = "other"
			case "expiry":
				record.Review.ExpiresAt = time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
			case "schema":
				record.Review.SchemaHash = "other"
			case "rules":
				record.Rules[0].Body = "not reviewed"
			case "generation":
				generation = "stale"
			}
			if mode == "expiry" || mode == "schema" || mode == "rules" {
				if err := n.DB.Put(ctx, "network_review", r.ReviewID, "w", record); err != nil {
					t.Fatal(err)
				}
			}
			result, err := n.ApplyReview(ctx, workspace, actor, r.ReviewID, []string{s.SessionID}, map[string]string{s.SessionID: generation})
			if mode == "generation" {
				if err != nil || result["state"] != "partial" {
					t.Fatal(result, err)
				}
			} else if err == nil {
				t.Fatal("invalid review applied", mode)
			}
			var current Session
			_, _ = n.DB.Get(ctx, "network_session", s.SessionID, &current)
			if current.Generation != s.Generation || current.Rules[0].Body != "original" {
				t.Fatal("rejected review mutated target", current)
			}
		})
	}
}
