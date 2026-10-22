package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"reflect"
	"testing"
	"time"
)

func TestApplyCannotAttachProvenanceAfterForeignOrStaleEditRejection(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(map[bool]string{false: "stale-same-rules", true: "foreign-same-rules"}[foreign], func(t *testing.T) {
			n := setupNet(t)
			ctx := context.Background()
			workspace := "w"
			if foreign {
				workspace = "other"
				if err := n.DB.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace}); err != nil {
					t.Fatal(err)
				}
			}
			rules := []Rule{}
			s, err := n.Open(ctx, Session{WorkspaceID: workspace, DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: rules})
			if err != nil {
				t.Fatal(err)
			}
			before := capturedSession(t, n, s.SessionID)
			var beforeBinding contracts.Binding
			if _, err = n.DB.Get(ctx, "binding", s.BindingID, &beforeBinding); err != nil {
				t.Fatal(err)
			}
			expected := s.Generation
			if !foreign {
				expected = "0"
			}
			result, err := applyRules(t, n, ctx, "w", []string{s.SessionID}, map[string]string{s.SessionID: expected}, rules)
			if err != nil || result["state"] != "partial" {
				t.Fatal(result, err)
			}
			rows := result["results"].([]map[string]any)
			if len(rows) != 1 || rows[0]["state"] != "failed" || rows[0]["generation"] != nil || rows[0]["bindingId"] != nil {
				t.Fatal(rows)
			}
			after := capturedSession(t, n, s.SessionID)
			var afterBinding contracts.Binding
			if _, err = n.DB.Get(ctx, "binding", s.BindingID, &afterBinding); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(beforeBinding, afterBinding) {
				t.Fatal("rejected edit changed provenance", after, afterBinding)
			}
		})
	}
}

func TestResumeConsumesCapturedBorrowerBeforeTouchingNewRunProducer(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	s := openMock(t, n, "manual")
	if _, err := n.Borrow(ctx, "w", s.DeviceID, "r1", true); err != nil {
		t.Fatal(err)
	}
	old := capturedSession(t, n, s.SessionID)
	if _, err := n.ActivateRun(ctx, "w", s.DeviceID, "r1", s.SessionID, "first", endpointTestClient(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := n.CloseRun(ctx, s.DeviceID, "r1"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Resume(ctx, "w", old); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Borrow(ctx, "w", s.DeviceID, "r2", true); err != nil {
		t.Fatal(err)
	}
	next, err := n.ActivateRun(ctx, "w", s.DeviceID, "r2", s.SessionID, "second", endpointTestClient(), []Rule{{ID: "new", Action: "mock", Status: 200, Body: "r2"}})
	if err != nil {
		t.Fatal(err)
	}
	before := capturedSession(t, n, s.SessionID)
	if before.Generation != old.Generation {
		t.Fatal("test must exercise ownership change without a rules revision")
	}
	if _, err := n.Resume(ctx, "w", old); err != store.ErrConflict {
		t.Fatal("stale closure adopted new owner", err)
	}
	after := capturedSession(t, n, s.SessionID)
	n.mu.Lock()
	current := n.listeners[s.DeviceID].current.Info
	n.mu.Unlock()
	if !reflect.DeepEqual(before, after) || current.BindingID != next.BindingID || current.State != "active" || !current.Ready {
		t.Fatal("stale resume touched new producer", after, current)
	}
	client := proxyClient(t, Session{Address: runAddress(t, n, next)})
	defer client.CloseIdleConnections()
	response, err := client.Get("http://upstream.invalid/home")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
}

func TestApplyResumeFailureCannotAdoptLaterSameRulesEdit(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	s := openMock(t, n, "before")
	n.mu.Lock()
	old := n.listeners[s.DeviceID].current
	old.Active.Add(1)
	n.mu.Unlock()
	released := false
	defer func() {
		if !released {
			old.Active.Add(-1)
		}
	}()
	rules := []Rule{{ID: "shared", Action: "mock", Status: 200, Body: "new"}}
	type outcome struct {
		result map[string]any
		err    error
	}
	finished := make(chan outcome, 1)
	go func() {
		r, e := applyRules(t, n, ctx, "w", []string{s.SessionID}, map[string]string{s.SessionID: s.Generation}, rules)
		finished <- outcome{r, e}
	}()
	deadline := time.After(5 * time.Second)
	for {
		wake := n.DB.Wake()
		n.mu.Lock()
		planned := n.listeners[s.DeviceID].current != old
		n.mu.Unlock()
		if planned {
			break
		}
		select {
		case <-wake:
		case <-deadline:
			t.Fatal("edit never reached activation drain")
		}
	}
	committed := capturedSession(t, n, s.SessionID)
	if committed.Generation != "2" || committed.State != "paused" {
		t.Fatal(committed)
	}
	later, err := n.edit(ctx, "w", s.SessionID, committed.Generation, rules, "", workspaceRevision(t, n))
	if err != nil || later.Generation != "3" {
		t.Fatal(later, err)
	}
	old.Active.Add(-1)
	released = true
	result := <-finished
	if result.err != nil || result.result["state"] != "partial" {
		t.Fatal(result)
	}
	rows := result.result["results"].([]map[string]any)
	if rows[0]["state"] != "committed_unconfirmed" || rows[0]["generation"] != "2" || rows[0]["mockSetId"] == "" || rows[0]["bindingId"] != nil {
		t.Fatal("failed resume lost its committed revision or adopted later generation", rows)
	}
	after := capturedSession(t, n, s.SessionID)
	if !reflect.DeepEqual(later, after) || after.MockSetID != "" {
		t.Fatal("later edit inherited failed apply", after)
	}
}

type policyChangeKeys struct {
	privacy.KeyStore
	onRead func()
}

func (k *policyChangeKeys) Get(key string) ([]byte, error) {
	if key == "workspace/w" && k.onRead != nil {
		call := k.onRead
		k.onRead = nil
		call()
	}
	return k.KeyStore.Get(key)
}

func TestReviewedApplyChecksWorkspaceRevisionAtRulesAdmission(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	s := openMock(t, n, "original")
	rules := []Rule{{ID: "new", Action: "mock", Status: 200, Body: "reviewed"}}
	review, err := n.Review(ctx, "w", "actor", rules, nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := &policyChangeKeys{KeyStore: n.Privacy.Keys}
	n.Privacy.Keys = keys
	keys.onRead = func() {
		var w contracts.Workspace
		if _, err := n.DB.Get(ctx, "workspace", "w", &w); err != nil {
			t.Fatal(err)
		}
		w.Policy["modelEgress"] = "local-only"
		if err := n.DB.Put(ctx, "workspace", "w", "w", w); err != nil {
			t.Fatal(err)
		}
	}
	// The mutation occurs while ForWorkspace is resolving the old snapshot,
	// after ApplyReview read it, and before the first rules admission transaction.
	if result, err := n.ApplyReview(ctx, "w", "actor", review.ReviewID, []string{s.SessionID}, map[string]string{s.SessionID: s.Generation}); err != store.ErrConflict || result != nil {
		t.Fatal(result, err)
	}
	if after := capturedSession(t, n, s.SessionID); !reflect.DeepEqual(s, after) {
		t.Fatal("stale review changed session", after)
	}
	if rows, err := n.DB.List(ctx, "mock_set", "w"); err != nil || len(rows) != 0 {
		t.Fatal("stale review admitted a mock revision", len(rows), err)
	}
}

func TestRunBindingKeepsItsOwnRulesProvenanceWhenManualSessionIsBorrowed(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	s := openMock(t, n, "manual")
	manualRules := []Rule{{ID: "manual", Action: "mock", Status: 200, Body: "manual"}}
	if result, err := applyRules(t, n, ctx, "w", []string{s.SessionID}, map[string]string{s.SessionID: s.Generation}, manualRules); err != nil || result["state"] != "applied" {
		t.Fatal(result, err)
	}
	manual := capturedSession(t, n, s.SessionID)
	if _, err := n.Borrow(ctx, "w", s.DeviceID, "run", true); err != nil {
		t.Fatal(err)
	}
	runRules := []Rule{{ID: "run", Action: "mock", Status: 200, Body: "run"}}
	binding, err := n.ActivateRun(ctx, "w", s.DeviceID, "run", s.SessionID, "attempt", endpointTestClient(), runRules)
	if err != nil || binding.MockRevision != rulesHash(runRules) || binding.MockSetID == manual.MockSetID {
		t.Fatal("run inherited unrelated manual mock provenance", binding, err)
	}
	if current := capturedSession(t, n, s.SessionID); current.MockSetID != manual.MockSetID || current.MockRevision != manual.MockRevision {
		t.Fatal("borrow overwrote saved manual provenance", current)
	}
}
