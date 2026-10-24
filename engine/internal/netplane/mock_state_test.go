package netplane

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func sequenceRule(stateID, exhaustion string) Rule {
	return Rule{ID: "sequence", Action: "mock", State: &contracts.NetworkMockStateSpec{StateID: stateID, Exhaustion: exhaustion, Sequence: []contracts.NetworkMockStep{
		{Count: 1, Response: contracts.NetworkMockResponse{Status: 200, Body: "first"}},
		{Count: 1, Response: contracts.NetworkMockResponse{Status: 201, Body: "second"}},
	}}}
}

func stateSession(t *testing.T, n *Netplane) Session {
	t.Helper()
	s, err := n.Open(context.Background(), Session{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func stateRequest(session Session, target string) (int, string, error) {
	proxy, _ := url.Parse("http://" + session.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second}).Get(target)
	if err != nil {
		return 0, "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	return response.StatusCode, string(body), err
}

func applyState(t *testing.T, n *Netplane, saved RuleRevision, sessions ...Session) []Session {
	t.Helper()
	ids, expected := []string{}, map[string]string{}
	for _, s := range sessions {
		ids = append(ids, s.SessionID)
		expected[s.SessionID] = s.Generation
	}
	result, err := n.ApplyRevision(context.Background(), "w", saved.Revision, ids, expected)
	if err != nil || result["state"] != "applied" {
		t.Fatal(result, err)
	}
	for i, s := range sessions {
		sessions[i] = capturedSession(t, n, s.SessionID)
	}
	return sessions
}

func TestMockStateIsolationAndExplicitSavedRevisionSharing(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(strconv.FormatBool(shared), func(t *testing.T) {
			n := setupNet(t)
			stateID := ""
			if shared {
				stateID = "checkout"
			}
			saved, err := n.SaveRules(context.Background(), "w", []Rule{sequenceRule(stateID, "failClosed")})
			if err != nil {
				t.Fatal(err)
			}
			sessions := applyState(t, n, saved, stateSession(t, n), stateSession(t, n))
			if (sessions[0].MockStates[0].StateRef == sessions[1].MockStates[0].StateRef) != shared {
				t.Fatal("incorrect state scope", sessions)
			}
			for i, s := range sessions {
				status, body, err := stateRequest(s, "http://fixture.invalid/sequence")
				want := "first"
				if shared && i == 1 {
					want = "second"
				}
				if err != nil || body != want || status < 200 || status > 201 {
					t.Fatal(status, body, err)
				}
			}
			if !shared {
				if _, body, err := stateRequest(sessions[0], "http://fixture.invalid/sequence"); err != nil || body != "second" {
					t.Fatal(body, err)
				}
			}
			if status, _, err := stateRequest(sessions[0], "http://fixture.invalid/sequence"); err != nil || status != 503 {
				t.Fatal("finite sequence did not exhaust", status, err)
			}
			if sessions[0].RuleRevision != saved.Revision {
				t.Fatal("saved revision lost", sessions[0])
			}
		})
	}
}

func TestMockStateConcurrentAllocationsAreAtomicAndDurable(t *testing.T) {
	n := setupNet(t)
	rule := sequenceRule("shared", "repeatLast")
	saved, err := n.SaveRules(context.Background(), "w", []Rule{rule})
	if err != nil {
		t.Fatal(err)
	}
	sessions := applyState(t, n, saved, stateSession(t, n), stateSession(t, n))
	var group sync.WaitGroup
	for i := range 24 {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			if status, _, err := stateRequest(sessions[i%2], "http://fixture.invalid/sequence"); err != nil || status < 200 || status > 201 {
				t.Error(status, err)
			}
		}(i)
	}
	group.Wait()
	view, err := n.MockState(context.Background(), "w", sessions[0].MockStates[0].StateRef, "1")
	if err != nil || view.Generation.Allocated != "24" {
		t.Fatal(view, err)
	}
	rows, err := n.DB.List(context.Background(), "network_mock_allocation", "w")
	if err != nil || len(rows) != 24 {
		t.Fatal(len(rows), err)
	}
	seen := map[string]bool{}
	for _, raw := range rows {
		var decision contracts.NetworkMockDecision
		if json.Unmarshal(raw, &decision) != nil || seen[decision.Ordinal] || decision.RuleRevision != saved.Revision {
			t.Fatal(string(raw))
		}
		seen[decision.Ordinal] = true
	}
	for i := 1; i <= 24; i++ {
		if !seen[strconv.Itoa(i)] {
			t.Fatal("gap in committed ordinals", i)
		}
	}
}

func TestMockStateResetPinsAndRestartContinuation(t *testing.T) {
	ctx := context.Background()
	n := setupNet(t)
	saved, err := n.SaveRules(ctx, "w", []Rule{sequenceRule("", "failClosed")})
	if err != nil {
		t.Fatal(err)
	}
	s := applyState(t, n, saved, stateSession(t, n))[0]
	pin := s.MockStates[0]
	if _, body, err := stateRequest(s, "http://fixture.invalid/sequence"); err != nil || body != "first" {
		t.Fatal(body, err)
	}
	reset, err := n.ResetMockState(ctx, "w", pin.StateRef, "1")
	if err != nil || reset.Generation.Generation != "2" {
		t.Fatal(reset, err)
	}
	if _, body, err := stateRequest(s, "http://fixture.invalid/sequence"); err != nil || body != "second" {
		t.Fatal("reset silently changed old binding", body, err)
	}
	if _, err := n.ResetMockState(ctx, "w", pin.StateRef, "1"); err == nil {
		t.Fatal("stale reset accepted")
	}
	result, err := n.ApplyRevision(ctx, "w", saved.Revision, []string{s.SessionID}, map[string]string{s.SessionID: s.Generation}, contracts.NetworkMockStateSelection{SessionID: s.SessionID, RuleID: pin.RuleID, StateRef: pin.StateRef, Generation: "2"})
	if err != nil || result["state"] != "applied" {
		t.Fatal(result, err)
	}
	s = capturedSession(t, n, s.SessionID)
	if s.MockStates[0].StateRef != pin.StateRef || s.MockStates[0].Generation != "2" {
		t.Fatal(s.MockStates)
	}
	if _, body, err := stateRequest(s, "http://fixture.invalid/sequence"); err != nil || body != "first" {
		t.Fatal(body, err)
	}
	oldBinding := s.BindingID
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := New(n.DB, n.Evidence)
	t.Cleanup(func() { restarted.Close() })
	if err := restarted.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	s, err = restarted.Resume(ctx, "w", capturedSession(t, restarted, s.SessionID))
	if err != nil {
		t.Fatal(err)
	}
	if s.BindingID == oldBinding || s.MockStates[0].StateRef != pin.StateRef || s.MockStates[0].Generation != "2" {
		t.Fatal("restart lost original state pin", s)
	}
	if _, body, err := stateRequest(s, "http://fixture.invalid/sequence"); err != nil || body != "second" {
		t.Fatal("restart reset the counter", body, err)
	}
	old, err := restarted.MockState(ctx, "w", pin.StateRef, "1")
	if err != nil || old.Generation.Allocated != "2" {
		t.Fatal("old generation changed", old, err)
	}
}

func TestMockStateExhaustionPassesOnlyAfterAnAllocatedDecision(t *testing.T) {
	n := setupNet(t)
	var upstream atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { upstream.Add(1); io.WriteString(w, "upstream") }))
	defer server.Close()
	saved, err := n.SaveRules(context.Background(), "w", []Rule{sequenceRule("", "passThrough")})
	if err != nil {
		t.Fatal(err)
	}
	s := applyState(t, n, saved, stateSession(t, n))[0]
	for _, want := range []string{"first", "second", "upstream"} {
		if _, body, err := stateRequest(s, server.URL); err != nil || body != want {
			t.Fatal(body, err)
		}
	}
	if upstream.Load() != 1 {
		t.Fatal("mock dispatched upstream", upstream.Load())
	}
}

func TestMockStateDatabaseFailureDoesNotSendOrConsume(t *testing.T) {
	n := setupNet(t)
	var upstream atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { upstream.Add(1) }))
	defer server.Close()
	saved, err := n.SaveRules(context.Background(), "w", []Rule{sequenceRule("", "passThrough")})
	if err != nil {
		t.Fatal(err)
	}
	s := applyState(t, n, saved, stateSession(t, n))[0]
	if _, err := n.DB.DB.Exec(`CREATE TRIGGER reject_mock_allocation BEFORE INSERT ON docs WHEN NEW.kind='network_mock_allocation' BEGIN SELECT RAISE(ABORT,'injected allocation failure'); END`); err != nil {
		t.Fatal(err)
	}
	if status, _, err := stateRequest(s, server.URL); err != nil || status != 503 {
		t.Fatal(status, err)
	}
	view, err := n.MockState(context.Background(), "w", s.MockStates[0].StateRef, "1")
	if err != nil || view.Generation.Allocated != "0" || upstream.Load() != 0 {
		t.Fatal("partial allocation or unsafe pass-through", view, upstream.Load(), err)
	}
	rows, err := n.DB.List(context.Background(), "network_mock_allocation", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestMockStateRejectsCrossRevisionAndLeavesStatelessTrafficUnallocated(t *testing.T) {
	n := setupNet(t)
	s := openMock(t, n, "static")
	if _, body, err := stateRequest(s, "http://fixture.invalid/home"); err != nil || body != "static" {
		t.Fatal(body, err)
	}
	for _, kind := range []string{"network_mock_state", "network_mock_generation", "network_mock_allocation"} {
		rows, err := n.DB.List(context.Background(), kind, "w")
		if err != nil || len(rows) != 0 {
			t.Fatal("stateless path created state work", kind, err)
		}
	}
	first, err := n.SaveRules(context.Background(), "w", []Rule{sequenceRule("shared", "repeatLast")})
	if err != nil {
		t.Fatal(err)
	}
	s = applyState(t, n, first, s)[0]
	second, err := n.SaveRules(context.Background(), "w", first.Rules)
	if err != nil {
		t.Fatal(err)
	}
	pin := s.MockStates[0]
	if _, err := n.ApplyRevision(context.Background(), "w", second.Revision, []string{s.SessionID}, map[string]string{s.SessionID: s.Generation}, contracts.NetworkMockStateSelection{SessionID: s.SessionID, RuleID: pin.RuleID, StateRef: pin.StateRef, Generation: pin.Generation}); err == nil {
		t.Fatal("content hash merged independent saved assets")
	}
	if _, err := n.MockState(context.Background(), "other", pin.StateRef, "1"); err == nil {
		t.Fatal("cross-workspace state read")
	}
	if _, err := n.ResetMockState(context.Background(), "other", pin.StateRef, "1"); err == nil {
		t.Fatal("cross-workspace reset")
	}
	if n.DB.DispatchError() != nil {
		t.Fatal("rejected scope poisoned unrelated runtime")
	}
}
