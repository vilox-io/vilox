package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestMockStateRestartRetainsOldSharedGenerationAfterReset(t *testing.T) {
	ctx := context.Background()
	n := setupNet(t)
	saved, err := n.SaveRules(ctx, "w", []Rule{sequenceRule("shared", "repeatLast")})
	if err != nil {
		t.Fatal(err)
	}
	sessions := applyState(t, n, saved, stateSession(t, n), stateSession(t, n))
	pin := sessions[0].MockStates[0]
	if _, body, err := stateRequest(sessions[0], "http://fixture.invalid/sequence"); err != nil || body != "first" {
		t.Fatal(body, err)
	}
	if _, err = n.ResetMockState(ctx, "w", pin.StateRef, "1"); err != nil {
		t.Fatal(err)
	}
	if err = n.Close(); err != nil {
		t.Fatal(err)
	}
	next := New(n.DB, n.Evidence)
	t.Cleanup(func() { next.Close() })
	if err = next.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	for i, s := range sessions {
		sessions[i], err = next.Resume(ctx, "w", capturedSession(t, next, s.SessionID))
		if err != nil {
			t.Fatal(err)
		}
		if sessions[i].MockStates[0].Generation != "1" {
			t.Fatal("resume selected reset head", sessions[i])
		}
	}
	for _, s := range sessions {
		if _, body, err := stateRequest(s, "http://fixture.invalid/sequence"); err != nil || body != "second" {
			t.Fatal(body, err)
		}
	}
	sessions[0] = applyState(t, next, saved, sessions[0])[0]
	if sessions[0].MockStates[0].Generation != "2" || sessions[1].MockStates[0].Generation != "1" {
		t.Fatal("apply moved an unselected binding", sessions)
	}
	if _, body, err := stateRequest(sessions[0], "http://fixture.invalid/sequence"); err != nil || body != "first" {
		t.Fatal(body, err)
	}
	if _, body, err := stateRequest(sessions[1], "http://fixture.invalid/sequence"); err != nil || body != "second" {
		t.Fatal(body, err)
	}
	old, _ := next.MockState(ctx, "w", pin.StateRef, "1")
	head, _ := next.MockState(ctx, "w", pin.StateRef, "2")
	if old.Generation.Allocated != "4" || head.Generation.Allocated != "1" {
		t.Fatal(old, head)
	}
}

func TestMockStateCanceledDeliveryKeepsOriginalDecision(t *testing.T) {
	n := setupNet(t)
	rule := sequenceRule("", "repeatLast")
	rule.DelayMs = 500
	s, err := n.Open(context.Background(), Session{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{rule}})
	if err != nil {
		t.Fatal(err)
	}
	proxy, _ := url.Parse("http://" + s.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://fixture.invalid/sequence", nil)
	done := make(chan error, 1)
	go func() {
		resp, err := (&http.Client{Transport: transport}).Do(req)
		if resp != nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		view, err := n.MockState(context.Background(), "w", s.MockStates[0].StateRef, "1")
		if err != nil {
			t.Fatal(err)
		}
		if view.Generation.Allocated == "1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("allocation never committed")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err = <-done; err == nil {
		t.Fatal("response completed before cancellation")
	}
	if _, body, err := stateRequest(s, "http://fixture.invalid/sequence"); err != nil || body != "second" {
		t.Fatal("unknown delivery refunded ordinal", body, err)
	}
	rows, err := n.DB.List(context.Background(), "network_mock_allocation", "w")
	if err != nil || len(rows) != 2 {
		t.Fatal(len(rows), err)
	}
	for _, raw := range rows {
		var decision contracts.NetworkMockDecision
		if json.Unmarshal(raw, &decision) != nil || decision.BindingID != s.BindingID {
			t.Fatal(string(raw))
		}
	}
}

func TestMockStateInitializationDoesNotHoldRegistryLock(t *testing.T) {
	for _, kind := range []string{"open", "activate"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			n := setupNet(t)
			active := stateSession(t, n)
			saved, err := n.SaveRules(ctx, "w", []Rule{sequenceRule("", "repeatLast")})
			if err != nil {
				t.Fatal(err)
			}
			// Occupy the actual single writer connection; state admission must wait for
			// its durable transaction, but an in-memory listener owner query must not.
			tx, err := n.DB.DB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			waits := n.DB.DB.Stats().WaitCount
			done := make(chan error, 1)
			go func() {
				if kind == "open" {
					_, err := n.Open(ctx, Session{SessionID: "opening", WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: saved.Rules, RuleRevision: saved.Revision})
					done <- err
				} else {
					_, err := n.activate(ctx, "w", active.DeviceID, active.SessionID, "manual", active.SessionID, "next", saved.Revision, saved.Rules, &active, nil, nil, &networkEnvironment{})
					done <- err
				}
			}()
			deadline := time.Now().Add(3 * time.Second)
			for n.DB.DB.Stats().WaitCount == waits {
				if time.Now().After(deadline) {
					t.Fatal("initializer did not wait for writer")
				}
				time.Sleep(time.Millisecond)
			}
			owner := make(chan error, 1)
			go func() { owner <- n.VerifyProxyListener(ctx, "w", active.SessionID, active.DeviceID, active.Address) }()
			select {
			case err := <-owner:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(500 * time.Millisecond):
				t.Fatal("state initialization monopolized registry")
			}
			n.mu.Lock()
			original := n.listeners[active.SessionID].current
			n.shuttingDown = true
			n.mu.Unlock()
			if err = tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			select {
			case err = <-done:
				if err == nil {
					t.Fatal("late initializer published after shutdown")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("initializer did not finish")
			}
			n.mu.Lock()
			unchanged := n.listeners[active.SessionID].current == original && n.listeners["opening"] == nil
			n.mu.Unlock()
			if !unchanged {
				t.Fatal("late admission replaced source")
			}
		})
	}
}

func TestMockStateSnapshotsFreezeGlobalAndBindingAllocations(t *testing.T) {
	ctx := context.Background()
	n := setupNet(t)
	saved, err := n.SaveRules(ctx, "w", []Rule{sequenceRule("shared", "repeatLast")})
	if err != nil {
		t.Fatal(err)
	}
	sessions := applyState(t, n, saved, stateSession(t, n), stateSession(t, n))
	for _, index := range []int{0, 1, 1} {
		if _, _, err := stateRequest(sessions[index], "http://fixture.invalid/sequence"); err != nil {
			t.Fatal(err)
		}
	}
	refs, snapshots, err := n.FreezeMockSnapshots(ctx, "w", []string{sessions[0].BindingID, sessions[1].BindingID})
	if err != nil || len(refs) != 1 || refs[0] != saved.Revision || len(snapshots) != 2 {
		t.Fatal(refs, snapshots, err)
	}
	if snapshots[0].AsOf == "" || snapshots[0].AsOf != snapshots[1].AsOf || snapshots[0].States[0].GlobalAllocated != "3" || snapshots[0].States[0].BindingAllocated != "1" || snapshots[1].States[0].BindingAllocated != "2" {
		t.Fatal(snapshots)
	}
	before, _ := json.Marshal(snapshots)
	if _, err = n.ResetMockState(ctx, "w", sessions[0].MockStates[0].StateRef, "1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err = stateRequest(sessions[1], "http://fixture.invalid/sequence"); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(snapshots)
	if string(before) != string(after) {
		t.Fatal("frozen state changed with live head")
	}
	snapshot, err := n.CaptureSnapshot(ctx, "w", sessions[0].SessionID)
	if err != nil || snapshot.MockState == nil || snapshot.RuleRevision != saved.Revision || snapshot.MockState.States[0].Generation != "1" || snapshot.MockState.States[0].GlobalAllocated != "4" {
		t.Fatal(snapshot, err)
	}
}

func TestMockStateNestedProtoPlanSharesBudgetAndRetiresWithProducer(t *testing.T) {
	static := typedPlanRule()
	rule := sequenceRule("shared", "repeatLast")
	rule.State.Sequence = []contracts.NetworkMockStep{{Count: 1, Response: contracts.NetworkMockResponse{Status: 200, Body: static.Body, MessageType: static.MessageType, SchemaSources: static.SchemaSources, SchemaRoots: static.SchemaRoots}}}
	other := rule
	other.ID = "other"
	other.Path = "/other"
	pool := nMemoryForTest()
	plan, err := compileRulePlan(context.Background(), pool, "w", []Rule{rule, other})
	if err != nil {
		t.Fatal(err)
	}
	if plan.compilations != 1 || plan.compiled[rule.ID].state != plan.compiled[other.ID].state {
		t.Fatal("same program repeatedly compiled")
	}
	binding := (&Netplane{}).newBinding("d", "s", "s", "manual", plan, "1", &networkEnvironment{})
	if !binding.enter() {
		t.Fatal("entry failed")
	}
	binding.stop()
	if usedRuleMemory(pool) == 0 {
		t.Fatal("state program retired before producer")
	}
	binding.Active.Add(-1)
	<-binding.Active.done
	if usedRuleMemory(pool) != 0 {
		t.Fatal("state plan budget leaked")
	}
	other.State = &contracts.NetworkMockStateSpec{StateID: "shared", Exhaustion: "failClosed", Sequence: rule.State.Sequence}
	if plan, err := compileRulePlan(context.Background(), pool, "w", []Rule{rule, other}); err == nil {
		plan.close()
		t.Fatal("shared state accepted different program")
	}
}

func TestMockStateFrozenScopeHasCanonicalIndependentProvenance(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	rules := []Rule{sequenceRule("shared", "repeatLast")}
	bindings := []contracts.Binding{}
	for i, scope := range []string{"checkout", "checkout", "search"} {
		run := []string{"first", "second", "third"}[i]
		s, err := n.Open(ctx, Session{WorkspaceID: "w", DeviceID: run, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
		if err != nil {
			t.Fatal(err)
		}
		prepareTestRoute(t, n, s)
		if _, err := n.Borrow(ctx, "w", s.SessionID, s.DeviceID, run); err != nil {
			t.Fatal(err)
		}
		binding, err := n.ActivateRun(ctx, "w", s.DeviceID, run, s.SessionID, run+"-attempt", endpointTestClient(), scope, rules, contracts.NetworkEnvironment{})
		if err != nil {
			t.Fatal(err)
		}
		bindings = append(bindings, binding)
		var asset RuleRevision
		if _, err = n.DB.GetInWorkspace(ctx, "network_rule_revision", binding.RuleRevision, "w", &asset); err != nil || asset.Revision != binding.RuleRevision || asset.RulesHash != rulesHash(rules) {
			t.Fatal(asset, err)
		}
	}
	if bindings[0].RuleRevision != bindings[1].RuleRevision || bindings[0].MockStates[0].StateRef != bindings[1].MockStates[0].StateRef {
		t.Fatal("same frozen scope did not share canonical asset", bindings)
	}
	if bindings[0].RuleRevision == bindings[2].RuleRevision || bindings[0].MockStates[0].StateRef == bindings[2].MockStates[0].StateRef {
		t.Fatal("equal bytes merged distinct frozen scopes", bindings)
	}
}

func TestMockStateSharedRulesKeepMatchedRuleAndOneOrdinalStream(t *testing.T) {
	n := setupNet(t)
	first := sequenceRule("shared", "failClosed")
	first.Path = "/one"
	second := first
	second.ID = "two"
	second.Path = "/two"
	s, err := n.Open(context.Background(), Session{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []Rule{first, second}})
	if err != nil {
		t.Fatal(err)
	}
	if s.MockStates[0].StateRef != s.MockStates[1].StateRef {
		t.Fatal(s.MockStates)
	}
	if _, body, err := stateRequest(s, "http://mock.invalid/one"); err != nil || body != "first" {
		t.Fatal(body, err)
	}
	if _, body, err := stateRequest(s, "http://mock.invalid/two"); err != nil || body != "second" {
		t.Fatal(body, err)
	}
	rows, err := n.DB.List(context.Background(), "network_mock_allocation", "w")
	if err != nil || len(rows) != 2 {
		t.Fatal(len(rows), err)
	}
	matched := map[string]string{}
	for _, row := range rows {
		var decision contracts.NetworkMockDecision
		if json.Unmarshal(row, &decision) != nil {
			t.Fatal(string(row))
		}
		matched[decision.Ordinal] = decision.RuleID
	}
	if matched["1"] != first.ID || matched["2"] != second.ID {
		t.Fatal(matched)
	}
}
