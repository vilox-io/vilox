package webview

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func registerWebAttempt(t *testing.T, m *Manager, scope Scope, d contracts.Device, id string) Scope {
	t.Helper()
	scope.AttemptID = id
	scope.OwnerScope = "run"
	if err := m.db.Put(context.Background(), "attempt", id, scope.WorkspaceID, contracts.Attempt{AttemptID: id, HoldID: scope.HoldID, DeviceID: d.DeviceID, Lifecycle: "running"}); err != nil {
		t.Fatal(err)
	}
	return scope
}

type attemptResourceAdapter struct {
	browsers []*browserDouble
	opened   int
	openErr  error
}

func (a *attemptResourceAdapter) Open(ctx context.Context, _ contracts.Device, _ string, _ Options, resources Resources) (Browser, error) {
	resource, err := resources.Prepare(ctx, "forward", map[string]any{"route": fmt.Sprintf("isolated-route-%d", a.opened)})
	if err != nil {
		return nil, err
	}
	if a.openErr != nil {
		return nil, a.openErr
	}
	browser := a.browsers[a.opened]
	a.opened++
	browser.closeHook = func() error {
		if browser.closeErr != nil {
			return browser.closeErr
		}
		return resources.Closed(context.Background(), resource, "isolated-owned-forward-absent")
	}
	return browser, nil
}

func attemptClosures(t *testing.T, m *Manager, s Scope) []contracts.ResourceClosure {
	t.Helper()
	rows, err := m.db.List(context.Background(), "closure", s.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	result := []contracts.ResourceClosure{}
	for _, raw := range rows {
		var resource contracts.ResourceClosure
		if err := json.Unmarshal(raw, &resource); err != nil {
			t.Fatal(err)
		}
		if resource.Metadata["attemptId"] == s.AttemptID {
			result = append(result, resource)
		}
	}
	return result
}

func TestAttemptsRetireTheirBrowserAndForwardBeforeNewAppGeneration(t *testing.T) {
	m, _, s, d, obs, browser := managerFixture(t)
	nextBrowser := &browserDouble{page: &protocolDouble{}, owner: Owner{App: s.App, ProcessID: "20", ProcessStart: "200", Proof: "new-app-generation"}}
	adapter := &attemptResourceAdapter{browsers: []*browserDouble{browser, nextBrowser}}
	m.adapters["android"] = adapter
	s = registerWebAttempt(t, m, s, d, "first-attempt")
	first, _ := bindAndInspect(t, m, s, d, obs)
	if _, err := m.Bind(context.Background(), s, d, obs, BindRequest{URL: first.URL, ParentContextID: first.ContextID, RootPath: []Root{{Kind: "shadow", Selector: "#host"}}}); err != nil {
		t.Fatal(err)
	}
	owner := m.bindings[first.ContextID].owner
	firstReleased := false
	owner.pins = append(owner.pins, evidencePin{s.AttemptID, func() {
		firstReleased = true
		for _, resource := range attemptClosures(t, m, s) {
			if resource.Status != "closed" || resource.ProofRef == "" {
				t.Error("evidence pin released before actual producer closure", resource)
			}
		}
	}})
	if err := m.CloseAttempt(context.Background(), s.WorkspaceID, s.AttemptID); err != nil {
		t.Fatal(err)
	}
	if !browser.closed || browser.closeCount != 1 || browser.page.closeCount != 1 || !firstReleased {
		t.Fatal("attempt producers retained", browser.closed, browser.closeCount, browser.page.closeCount, firstReleased)
	}
	if _, err := m.Inspect(context.Background(), s, d, obs, InspectRequest{ContextID: first.ContextID, Selector: testID("web-name")}); err == nil {
		t.Fatal("retired attempt read admitted")
	}
	next := registerWebAttempt(t, m, s, d, "second-attempt")
	second, _ := bindAndInspect(t, m, next, d, obs)
	if adapter.opened != 2 || second.ContextID == first.ContextID || m.bindings[second.ContextID].owner == owner || nextBrowser.closed {
		t.Fatal("next attempt reused the previous App's browser")
	}
	if _, err := m.Inspect(context.Background(), next, d, obs, InspectRequest{ContextID: first.ContextID, Selector: testID("web-name")}); err == nil {
		t.Fatal("new attempt rebound an old context")
	}
	if err := m.CloseAttempt(context.Background(), next.WorkspaceID, next.AttemptID); err != nil {
		t.Fatal(err)
	}
	if !nextBrowser.closed || nextBrowser.closeCount != 1 || nextBrowser.page.closeCount != 1 {
		t.Fatal("next attempt retained its browser or page")
	}
	closures, err := m.CloseOwner(context.Background(), s.WorkspaceID, s.OwnerID)
	if err != nil || len(closures) != 4 {
		t.Fatal(err)
	}
	for _, resource := range closures {
		if resource.OwnerID != s.OwnerID || resource.OwnerScope != "run" || resource.Status != "closed" || resource.ProofRef == "" || resource.Metadata["attemptId"] != s.AttemptID && resource.Metadata["attemptId"] != next.AttemptID {
			t.Fatal("attempt closure lost run ownership or its actual receipt", resource)
		}
	}
}

func TestAttemptPageClosureFailureRemainsCriticalAndCannotBeErasedByOwnerClose(t *testing.T) {
	m, _, s, d, obs, browser := managerFixture(t)
	s = registerWebAttempt(t, m, s, d, "attempt")
	bindAndInspect(t, m, s, d, obs)
	released := false
	m.browsers[browserKey(s, d.DeviceID)].pins = append(m.browsers[browserKey(s, d.DeviceID)].pins, evidencePin{s.AttemptID, func() { released = true }})
	browser.page.closeErr = errors.New("reader producer still live")
	if err := m.CloseAttempt(context.Background(), s.WorkspaceID, s.AttemptID); err == nil {
		t.Fatal("failed page closure passed")
	}
	if released {
		t.Fatal("failed closure released retained evidence")
	}
	browser.page.closeErr = nil
	closures, err := m.CloseOwner(context.Background(), s.WorkspaceID, s.OwnerID)
	if err == nil {
		t.Fatal("run closure erased a child failure")
	}
	found := false
	for _, closure := range closures {
		if closure.Kind == "webview_browser" {
			found = closure.Critical && closure.RequiredForVerdict && closure.Status == "unresolved" && closure.Metadata["attemptId"] == s.AttemptID
		}
	}
	if !found {
		t.Fatal("attempt failure lacks a durable critical child", closures)
	}
}

func TestTargetsOnlyAttemptsCloseTheirOwnForwardAndPins(t *testing.T) {
	m, _, s, d, obs, first := managerFixture(t)
	second := &browserDouble{page: &protocolDouble{}, owner: first.owner}
	adapter := &attemptResourceAdapter{browsers: []*browserDouble{first, second}}
	m.adapters["android"] = adapter
	s = registerWebAttempt(t, m, s, d, "first-attempt")
	next := registerWebAttempt(t, m, s, d, "second-attempt")
	for _, scope := range []Scope{s, next} {
		if _, err := m.Targets(context.Background(), scope, d, obs); err != nil {
			t.Fatal(err)
		}
	}
	firstReleased, secondReleased := false, false
	m.browsers[browserKey(s, d.DeviceID)].pins = append(m.browsers[browserKey(s, d.DeviceID)].pins, evidencePin{s.AttemptID, func() { firstReleased = true }})
	m.browsers[browserKey(next, d.DeviceID)].pins = append(m.browsers[browserKey(next, d.DeviceID)].pins, evidencePin{next.AttemptID, func() { secondReleased = true }})
	if err := m.CloseAttempt(context.Background(), s.WorkspaceID, s.AttemptID); err != nil {
		t.Fatal(err)
	}
	if !first.closed || first.closeCount != 1 || first.page.closeCount != 0 || second.closed || !firstReleased || secondReleased {
		t.Fatal("targets-only retirement crossed attempts or left its producer live")
	}
	for _, resource := range attemptClosures(t, m, s) {
		if resource.Status != "closed" || resource.ProofRef == "" {
			t.Fatal("targets-only resource not closed", resource)
		}
	}
	for _, resource := range attemptClosures(t, m, next) {
		if resource.Status != "pending" || resource.ProofRef != "" {
			t.Fatal("neighbouring resource was changed", resource)
		}
	}
	if _, err := m.Targets(context.Background(), next, d, obs); err != nil || adapter.opened != 2 {
		t.Fatal("live next attempt lost its browser", err)
	}
	if err := m.CloseAttempt(context.Background(), next.WorkspaceID, next.AttemptID); err != nil || !second.closed || !secondReleased {
		t.Fatal("next attempt producer not retired", err)
	}
}

func TestAttemptForwardClosureFailureIsDurableAndDoesNotReleasePins(t *testing.T) {
	m, _, s, d, obs, browser := managerFixture(t)
	m.adapters["android"] = &attemptResourceAdapter{browsers: []*browserDouble{browser}}
	s = registerWebAttempt(t, m, s, d, "attempt")
	if _, err := m.Targets(context.Background(), s, d, obs); err != nil {
		t.Fatal(err)
	}
	released := false
	m.browsers[browserKey(s, d.DeviceID)].pins = append(m.browsers[browserKey(s, d.DeviceID)].pins, evidencePin{s.AttemptID, func() { released = true }})
	browser.closeErr = errors.New("owned forward absence unconfirmed")
	if err := m.CloseAttempt(context.Background(), s.WorkspaceID, s.AttemptID); err == nil || released {
		t.Fatal("unclosed forward passed retirement or released pins", err)
	}
	if _, err := m.Targets(context.Background(), s, d, obs); err == nil {
		t.Fatal("failed retired attempt admitted a new target read")
	}
	browser.closeErr = nil
	if _, err := m.CloseOwner(context.Background(), s.WorkspaceID, s.OwnerID); err == nil || released || browser.closeCount != 1 {
		t.Fatal("later owner closure erased or retried the failed producer", err)
	}
	for _, resource := range attemptClosures(t, m, s) {
		if !resource.Critical || !resource.RequiredForVerdict || resource.Status == "closed" || resource.ProofRef != "" {
			t.Fatal("failed attempt resource became a successful receipt", resource)
		}
	}
}

func TestAttemptSetupHalfFailureRemainsVisibleWithoutRegisteredBrowser(t *testing.T) {
	m, _, s, d, obs, _ := managerFixture(t)
	m.adapters["android"] = &attemptResourceAdapter{openErr: errors.New("forward creation reply unconfirmed")}
	s = registerWebAttempt(t, m, s, d, "attempt")
	if _, err := m.Targets(context.Background(), s, d, obs); err == nil || len(m.allBrowsers) != 0 {
		t.Fatal("half setup unexpectedly published a browser", err)
	}
	if err := m.CloseAttempt(context.Background(), s.WorkspaceID, s.AttemptID); err == nil {
		t.Fatal("half setup resource disappeared from attempt retirement")
	}
	resources := attemptClosures(t, m, s)
	if len(resources) != 2 {
		t.Fatal("half setup lost resource attribution", resources)
	}
	for _, resource := range resources {
		if resource.Kind == "webview_forward" && (resource.Status != "pending" || resource.ProofRef != "" || !resource.Critical) {
			t.Fatal("unknown forward reported closed", resource)
		}
	}
}

func TestAttemptRetirementDoesNotCloseManualHoldBrowser(t *testing.T) {
	m, _, s, d, obs, browser := managerFixture(t)
	adapter := &attemptResourceAdapter{browsers: []*browserDouble{browser}}
	m.adapters["android"] = adapter
	if _, err := m.Targets(context.Background(), s, d, obs); err != nil {
		t.Fatal(err)
	}
	if err := m.CloseAttempt(context.Background(), s.WorkspaceID, "unrelated-attempt"); err != nil || browser.closed {
		t.Fatal("attempt retirement closed manual hold", err)
	}
	if _, err := m.Targets(context.Background(), s, d, obs); err != nil || adapter.opened != 1 {
		t.Fatal("manual hold did not retain its own browser", err)
	}
	closures, err := m.CloseOwner(context.Background(), s.WorkspaceID, s.OwnerID)
	if err != nil || !browser.closed || len(closures) != 2 {
		t.Fatal("manual owner failed to close its resources", err)
	}
	for _, resource := range closures {
		if _, exists := resource.Metadata["attemptId"]; exists {
			t.Fatal("manual resource attributed to automation attempt")
		}
	}
}

func TestResourceClosureCannotUseAnotherAttemptWithSameRunAndDevice(t *testing.T) {
	m, _, s, d, _, _ := managerFixture(t)
	s = registerWebAttempt(t, m, s, d, "first-attempt")
	sink := &resourceSink{manager: m, scope: s, device: d}
	metadata := map[string]any{"attemptId": "caller-cannot-change-owner"}
	id, err := sink.Prepare(context.Background(), "forward", metadata)
	if err != nil {
		t.Fatal(err)
	}
	next := registerWebAttempt(t, m, s, d, "second-attempt")
	wrong := &resourceSink{manager: m, scope: next, device: d}
	if err := wrong.Closed(context.Background(), id, "unrelated-proof"); err == nil {
		t.Fatal("neighbour attempt supplied another forward's closure")
	}
	if err := sink.Closed(context.Background(), id, "owned-forward-absent"); err != nil {
		t.Fatal(err)
	}
	if metadata["attemptId"] != "caller-cannot-change-owner" {
		t.Fatal("resource attribution mutated adapter metadata")
	}
}

func TestExplicitFreshBindAfterAppRestartRetiresOldOwnerWithoutRebindingOldContext(t *testing.T) {
	m, _, s, d, obs, old := managerFixture(t)
	first, _ := bindAndInspect(t, m, s, d, obs)
	old.owner.ProcessID = "20"
	old.owner.ProcessStart = "200"
	old.owner.Proof = "new-app-generation"
	next := &browserDouble{page: &protocolDouble{}, owner: old.owner}
	m.adapters["android"].(adapterDouble).browsers[d.DeviceID] = next
	if _, err := m.Inspect(context.Background(), s, d, obs, InspectRequest{ContextID: first.ContextID, Selector: testID("web-name")}); err == nil {
		t.Fatal("old context followed a restarted App")
	}
	second, _ := bindAndInspect(t, m, s, d, obs)
	if !old.closed || next.closed || second.DocumentID == first.DocumentID || len(m.allBrowsers) != 2 {
		t.Fatal("explicit bind did not replace the owned browser")
	}
	if _, err := m.Inspect(context.Background(), s, d, obs, InspectRequest{ContextID: first.ContextID, Selector: testID("web-name")}); err == nil {
		t.Fatal("old context was silently rebound")
	}
	closures, err := m.CloseOwner(context.Background(), s.WorkspaceID, s.OwnerID)
	if err != nil || !next.closed || len(closures) != 2 {
		t.Fatal("replaced browser escaped run closure", closures, err)
	}
}

func TestNthZeroKeepsPresenceAndMissingIndexIsRejected(t *testing.T) {
	zero := int64(0)
	selector := Selector{Steps: []SelectorStep{{Kind: "css", Value: "input"}, {Kind: "nth", Index: &zero}}}
	raw, err := json.Marshal(selector)
	if err != nil || validateSelector(selector) != nil {
		t.Fatal(string(raw), err)
	}
	var decoded map[string]any
	if json.Unmarshal(raw, &decoded) != nil || decoded["steps"].([]any)[1].(map[string]any)["index"] != float64(0) {
		t.Fatal("nth(0) lost its index", string(raw))
	}
	if validateSelector(Selector{Steps: []SelectorStep{{Kind: "nth"}}}) == nil {
		t.Fatal("missing index became nth(0)")
	}
}
