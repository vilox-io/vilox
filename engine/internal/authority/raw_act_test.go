package authority

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type rawActProvider struct {
	providers.Provider
	registry             *providers.AgentRegistry
	authority            atomic.Pointer[Authority]
	requests, dispatches atomic.Int32
	queries, contexts    atomic.Int32
	wire                 atomic.Pointer[map[string]any]
	query                func(http.ResponseWriter, *http.Request, contracts.NativeActQuery)
	beforeExecute        func(context.Context, contracts.NativeCommand)
	beforeProbe          func(context.Context)
	app                  string
	endpoint             string
}

func (p *rawActProvider) ProbeControl(ctx context.Context, d contracts.Device) error {
	if p.beforeProbe != nil {
		p.beforeProbe(ctx)
	}
	return p.Provider.ProbeControl(ctx, d)
}

func (p *rawActProvider) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.dispatches.Add(1)
	if p.beforeExecute != nil {
		p.beforeExecute(ctx, command)
	}
	return p.registry.Execute(ctx, d, command)
}

func (p *rawActProvider) AppContext(ctx context.Context, d contracts.Device) (string, error) {
	p.contexts.Add(1)
	if p.app != "" {
		return p.app, nil
	}
	return p.Provider.AppContext(ctx, d)
}
func (p *rawActProvider) QueryAct(ctx context.Context, d contracts.Device, q contracts.NativeActQuery) (contracts.NativeActQueryResult, error) {
	return p.registry.QueryAct(ctx, d, q)
}
func fullActSupport() *contracts.NativeActSupport {
	return &contracts.NativeActSupport{Actions: []string{"tap", "longPress", "doubleTap", "type", "key", "swipe", "drag", "pinch", "setChecked", "scrollUntil"}, SelectorFields: []string{"id", "class", "package", "role", "text", "label", "placeholder", "hint", "enabled", "visible", "clickable", "checked", "focused", "scrollable", "selected", "editable"}, SelectorOperators: []string{"identity", "and", "or", "nth", "descendant", "filter"}, TextMatches: []string{"exact", "contains", "regex"}, RegexDialect: "re2-linear", RegexFlags: []string{"i", "m", "s"}, TypeModes: []string{"append", "replace", "keys"}, Keys: []string{"Enter", "Backspace", "Escape", "Back", "Home", "Tab"}, VerifyKinds: []string{"none", "valueEquals", "gone", "appears"}, CaptureKinds: []string{"none", "afterScreenshot", "afterTreeDiff"}}
}

// Only the SDK endpoint is a fixture. Authority, FULL SQLite, provider Act
// routing, JSON/HTTP and result validation use their production implementations.
func rawActFixture(t testing.TB, reply func(http.ResponseWriter, *http.Request, contracts.NativeActRequest)) (*Authority, *rawActProvider, contracts.Hold) {
	t.Helper()
	a, base, h := setup(t)
	d, err := a.Device(context.Background(), h.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	d.PreparationID = "raw-act-preparation"
	h.PrincipalID = "raw-act-owner"
	if err := a.Store.Put(context.Background(), "principal", h.PrincipalID, "", authz.Principal{ID: h.PrincipalID, Kind: "client", Scopes: []string{"control.manual"}, Workspaces: []string{"w"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Put(context.Background(), "hold", h.HoldID, "w", h); err != nil {
		t.Fatal(err)
	}
	prep := contracts.PreparationRecord{PreparationID: d.PreparationID, WorkspaceID: "w", DeviceID: d.DeviceID, State: "completed", CandidateDevice: d}
	if err := a.Store.Put(context.Background(), "preparation", prep.PreparationID, "w", prep); err != nil {
		t.Fatal(err)
	}
	d.Capabilities["act"] = contracts.Capability{Operation: "act", Status: "available", CertaintyMode: "native_rpc", ActSupport: fullActSupport()}
	if err := a.Store.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	p := &rawActProvider{Provider: base, registry: providers.NewRegistry()}
	p.authority.Store(a)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/act/query" {
			p.queries.Add(1)
			var query contracts.NativeActQuery
			if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			if p.query == nil {
				t.Error("unexpected Act query")
				w.WriteHeader(500)
				return
			}
			p.query(w, r, query)
			return
		}
		p.requests.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v2/act" {
			t.Error("Act used another route", r.Method, r.URL.Path)
		}
		var request contracts.NativeActRequest
		raw, readErr := io.ReadAll(r.Body)
		if readErr != nil {
			t.Error(readErr)
			w.WriteHeader(400)
			return
		}
		var wire map[string]any
		if err := contracts.DecodeJSON(raw, &wire); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		p.wire.Store(&wire)
		if err := contracts.DecodeJSON(raw, &request); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		var input contracts.NativeInput
		authority := p.authority.Load()
		_, err := authority.Store.Get(r.Context(), "input", request.ActionID, &input)
		current, deviceErr := authority.Device(r.Context(), h.DeviceID)
		if err != nil || deviceErr != nil || input.Operation != "act" || input.StudioState != "dispatching" || input.Settlement != "running" || current.ActiveInputID != request.ActionID || input.Sequence != request.Sequence || input.SessionID != request.SessionID || input.HoldID != h.HoldID {
			t.Error("device received Act before its durable dispatch barrier", request, input, current, err, deviceErr)
		}
		reply(w, r, request)
	}))
	t.Cleanup(server.Close)
	p.endpoint = server.URL
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := agent.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if err := p.registry.Bind(d, agent); err != nil {
		t.Fatal(err)
	}
	a.providers[d.Platform] = p
	return a, p, h
}
func rawActParams(timeout any) map[string]any {
	return map[string]any{"app": "dev.vilox.fixture", "action": map[string]any{"kind": "tap"}, "target": map[string]any{"selector": map[string]any{"id": "login"}}, "timeoutMs": timeout}
}
func rawActReply(r contracts.NativeActRequest, effect, failure string) contracts.NativeActResult {
	return contracts.NativeActResult{ActionID: r.ActionID, SessionID: r.SessionID, Effect: effect, Failure: failure, Target: contracts.NativeActTargetInfo{Bounds: []int64{10, 20, 30, 40}, MatchCount: 1, NodeRef: "login"}, Timing: contracts.NativeActTiming{Resolve: 1, Wait: 2, Act: 3, Verify: 4}}
}
func rawActApplied(w http.ResponseWriter, _ *http.Request, r contracts.NativeActRequest) {
	_ = json.NewEncoder(w).Encode(rawActReply(r, "applied", ""))
}

func TestRawActRequiresDurableAdmissionBeforeDispatch(t *testing.T) {
	for _, event := range []string{"", "input.updated", "input.dispatching"} {
		t.Run(event, func(t *testing.T) {
			a, p, h := rawActFixture(t, rawActApplied)
			var failed *atomic.Bool
			if event != "" {
				failed = admissionWriteHook(t, a, event, true, true, nil)
			}
			input, err := a.Input(context.Background(), "w", h.HoldID, "", "raw-act", "act", rawActParams(30000), "")
			if event != "" {
				if err == nil || !failed.Load() || p.dispatches.Load() != 0 || p.requests.Load() != 0 || a.Store.DispatchError() == nil {
					t.Fatal("failed admission entered Act producer", input, err)
				}
				return
			}
			if err != nil || !contracts.CompletedInput(input) || input.Execution.Act == nil || input.Execution.Act.Effect != "applied" || p.dispatches.Load() != 1 || p.requests.Load() != 1 {
				t.Fatal(input, err, p.dispatches.Load(), p.requests.Load())
			}
			var retained contracts.NativeInput
			if _, err := a.Store.Get(context.Background(), "input", input.InputID, &retained); err != nil || !reflect.DeepEqual(retained.Execution, input.Execution) {
				t.Fatal("Act result was not durably settled", retained, err)
			}
			observations, err := a.Store.List(context.Background(), "observation", "w")
			if err != nil || len(observations) != 0 {
				t.Fatal("Raw Act required a host capture", len(observations), err)
			}
		})
	}
}
func TestRawActRejectsAppOutsidePolicyBeforeAdmission(t *testing.T) {
	a, p, h := rawActFixture(t, rawActApplied)
	params := rawActParams(30000)
	params["app"] = "dev.vilox.undeclared"
	input, err := a.Input(context.Background(), "w", h.HoldID, "", "foreign-app-act", "act", params, "")
	if err == nil || err.Error() != "APP_CONTEXT_OUT_OF_SCOPE" || input.InputID != "" || p.dispatches.Load() != 0 || p.requests.Load() != 0 {
		t.Fatal("Raw Act escaped App scope", input, err)
	}
	if _, err := a.Store.Get(context.Background(), "input", "foreign-app-act", &input); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("foreign Act acquired a reservation", input, err)
	}
}
func TestRawActPreservesAppliedEffectWhenVerificationFails(t *testing.T) {
	a, p, h := rawActFixture(t, func(w http.ResponseWriter, _ *http.Request, r contracts.NativeActRequest) {
		result := rawActReply(r, "applied", "VERIFY_FAILED")
		result.After.CaptureSeq, result.After.AppContext = "after-1", r.App
		result.After.TreeDiff = []contracts.NativeActDiffEntry{{Change: "changed", NodeRef: "login", Text: "updated"}}
		_ = json.NewEncoder(w).Encode(result)
	})
	params := rawActParams(30000)
	params["verify"] = map[string]any{"kind": "gone"}
	input, err := a.Input(context.Background(), "w", h.HoldID, "", "verify-failed-act", "act", params, "")
	if err != nil || input.Settlement != "settled_error" || !input.Partial || input.ErrorCode != "VERIFY_FAILED" || input.Execution.Act == nil || input.Execution.Act.Effect != "applied" || input.Execution.Act.After.TreeDiff != nil || input.Execution.Act.After.CaptureSeq != "after-1" {
		t.Fatal("verify failure rewrote the applied effect", input, err)
	}
	refs, err := a.actEvidenceRefs(context.Background(), "w", input.InputID)
	if err != nil || len(refs) != 1 {
		t.Fatal(refs, err)
	}
	body, _, release, err := a.Evidence.ReadModelOwned(context.Background(), refs[0], "w")
	if err != nil {
		t.Fatal(err)
	}
	release()
	var diff struct {
		Changes []contracts.NativeActDiffEntry `json:"changes"`
	}
	if err := contracts.DecodeJSON(body, &diff); err != nil || len(diff.Changes) != 1 || diff.Changes[0].NodeRef != "login" {
		t.Fatal("diff did not enter formal Evidence", diff, err)
	}
	again, err := a.Input(context.Background(), "w", h.HoldID, "", input.InputID, "act", params, "")
	if err != nil || !reflect.DeepEqual(again.Execution, input.Execution) || again.Settlement != input.Settlement || !again.Partial || p.dispatches.Load() != 1 || p.requests.Load() != 1 {
		t.Fatal("query lost or replayed Act", again, err)
	}
	d := capturedDevice(t, a, context.Background(), h.DeviceID)
	if d.Fenced || d.ActiveInputID != "" {
		t.Fatal("terminal verify failure became an unknown effect", d)
	}
}
func TestRawActUnknownFencesDeviceAndRepeatedIDNeverResends(t *testing.T) {
	a, p, h := rawActFixture(t, func(w http.ResponseWriter, _ *http.Request, r contracts.NativeActRequest) {
		_ = json.NewEncoder(w).Encode(rawActReply(r, "unknown", "INJECTION_UNCONFIRMED"))
	})
	params := rawActParams(30000)
	input, err := a.Input(context.Background(), "w", h.HoldID, "", "unknown-act", "act", params, "")
	var interrupted *Error
	if !errors.As(err, &interrupted) || interrupted.Code != "NATIVE_EXECUTION_INTERRUPTED" || input.Settlement != "interrupted" || !input.Partial || input.Execution.Act == nil || input.Execution.Act.Effect != "unknown" {
		t.Fatal("unknown Act lost its original result", input, err)
	}
	for range 2 {
		again, err := a.Input(context.Background(), "w", h.HoldID, "", input.InputID, "act", params, "")
		if !errors.As(err, &interrupted) || !reflect.DeepEqual(again.Execution, input.Execution) || again.Settlement != "interrupted" {
			t.Fatal(again, err)
		}
	}
	d := capturedDevice(t, a, context.Background(), h.DeviceID)
	if !d.Fenced || d.ActiveInputID != input.InputID {
		t.Fatal("unknown Act left device dispatchable", d)
	}
	if _, err := a.Input(context.Background(), "w", h.HoldID, "", "after-unknown-act", "act", params, ""); err == nil || p.dispatches.Load() != 1 || p.requests.Load() != 1 {
		t.Fatal("unknown Act permitted new work or replay", err, p.dispatches.Load(), p.requests.Load())
	}
}

func TestRawActUsesExplicitLifecycleDeadlineAndEarlierCallerDeadline(t *testing.T) {
	for _, callerFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "explicit", true: "caller"}[callerFirst], func(t *testing.T) {
			a, p, h := rawActFixture(t, rawActApplied)
			a.SetSettleTimeoutForTest(time.Nanosecond)
			ctx := context.Background()
			callerDeadline := time.Now().Add(time.Hour)
			if callerFirst {
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, callerDeadline)
				defer cancel()
			}
			var actual time.Time
			p.beforeExecute = func(ctx context.Context, _ contracts.NativeCommand) { actual, _ = ctx.Deadline() }
			timeoutMs := int64(600001)
			if callerFirst {
				timeoutMs = 7200000
			}
			before := time.Now()
			input, err := a.Input(ctx, "w", h.HoldID, "", "deadline-act", "act", rawActParams(timeoutMs), "")
			after := time.Now()
			if err != nil || !contracts.CompletedInput(input) {
				t.Fatal(input, err)
			}
			if callerFirst {
				if !actual.Equal(callerDeadline) {
					t.Fatal("earlier caller deadline lost", actual, callerDeadline)
				}
			} else if actual.Before(before.Add(time.Duration(timeoutMs)*time.Millisecond)) || actual.After(after.Add(time.Duration(timeoutMs)*time.Millisecond)) {
				t.Fatal("generic inputSettle or implicit ceiling replaced explicit Act deadline", actual, before, after)
			}
		})
	}
}
func TestRawActDeadlineIncludesWaitingForNativeLane(t *testing.T) {
	a, p, h := rawActFixture(t, rawActApplied)
	release, err := a.nativeTurn(context.Background(), h.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	input, err := a.Input(context.Background(), "w", h.HoldID, "", "queued-act", "act", rawActParams(20), "")
	if !errors.Is(err, context.DeadlineExceeded) || input.InputID != "" || p.dispatches.Load() != 0 || a.Store.DispatchError() != nil {
		t.Fatal("queued Act escaped total deadline or poisoned storage", input, err)
	}
}

func TestRawActQueueTimeIsDeductedFromActualDeviceBudget(t *testing.T) {
	var wireTimeout atomic.Int64
	a, p, h := rawActFixture(t, func(w http.ResponseWriter, r *http.Request, request contracts.NativeActRequest) {
		wireTimeout.Store(request.TimeoutMs)
		rawActApplied(w, r, request)
	})
	d := capturedDevice(t, a, context.Background(), h.DeviceID)
	d.Control.CheckedAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	if err := a.Store.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	release, err := a.nativeTurn(context.Background(), h.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	started := make(chan struct{}, 1)
	p.beforeProbe = func(context.Context) { started <- struct{}{} }
	var deadline time.Time
	p.beforeExecute = func(ctx context.Context, _ contracts.NativeCommand) { deadline, _ = ctx.Deadline() }
	type outcome struct {
		input contracts.NativeInput
		err   error
	}
	done := make(chan outcome, 1)
	params := rawActParams(30000)
	original, _ := json.Marshal(params)
	identity, _ := json.Marshal(map[string]any{"operation": "act", "params": params, "observationId": ""})
	go func() {
		input, err := a.Input(context.Background(), "w", h.HoldID, "", "queue-budget-act", "act", params, "")
		done <- outcome{input, err}
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("Act did not begin its lifecycle before the occupied native lane")
	}
	// Hold the real native lane while the already-started lifecycle spends
	// time. No admission or SDK dispatch can pass this owner.
	select {
	case result := <-done:
		t.Fatal("Act passed an occupied native lane", result)
	case <-time.After(200 * time.Millisecond):
	}
	if p.dispatches.Load() != 0 || p.requests.Load() != 0 {
		t.Fatal("Act dispatched while its native lane was occupied")
	}
	releasedAt := time.Now()
	release()
	release = nil
	var result outcome
	select {
	case result = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Act did not finish after its native lane was released")
	}
	if result.err != nil || !contracts.CompletedInput(result.input) {
		t.Fatal(result.input, result.err)
	}
	if got := wireTimeout.Load(); got < 1 || got > deadline.Sub(releasedAt).Milliseconds() || got >= 29800 {
		t.Fatal("device regained the original timeout after waiting in Authority", got, deadline, releasedAt)
	}
	audit, _ := json.Marshal(result.input.Payload)
	retained, _ := json.Marshal(params)
	if string(audit) != string(original) || string(retained) != string(original) || result.input.PayloadHash != digest.Hash(identity) {
		t.Fatal("shortening the wire budget changed the request identity or audit", result.input, string(audit), string(retained))
	}
	again, err := a.Input(context.Background(), "w", h.HoldID, "", result.input.InputID, "act", params, "")
	if err != nil || again.PayloadHash != result.input.PayloadHash || !reflect.DeepEqual(again.Execution, result.input.Execution) || p.dispatches.Load() != 1 || p.requests.Load() != 1 {
		t.Fatal("queue budget changed an idempotent query", again, err)
	}
}

func TestRawActCallerCancellationStopsWrittenRequestWithoutReplay(t *testing.T) {
	entered := make(chan struct{})
	a, p, h := rawActFixture(t, func(_ http.ResponseWriter, r *http.Request, _ contracts.NativeActRequest) {
		close(entered)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		input contracts.NativeInput
		err   error
	}
	done := make(chan outcome, 1)
	params := rawActParams(200000)
	go func() {
		input, err := a.Input(ctx, "w", h.HoldID, "", "cancel-act", "act", params, "")
		done <- outcome{input, err}
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("Act did not reach native endpoint")
	}
	cancel()
	var result outcome
	select {
	case result = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("written Act ignored caller cancellation")
	}
	if result.err == nil || result.input.Settlement != "interrupted" {
		t.Fatal("written cancellation invented a known effect", result)
	}
	if d := capturedDevice(t, a, context.Background(), h.DeviceID); !d.Fenced {
		t.Fatal("written cancellation left device dispatchable", d)
	}
	_, _ = a.Input(context.Background(), "w", h.HoldID, "", result.input.InputID, "act", params, "")
	if p.dispatches.Load() != 1 || p.requests.Load() != 1 {
		t.Fatal("cancelled Act replayed", p.dispatches.Load(), p.requests.Load())
	}
}
func TestRawActRejectsOnlyInvalidOrUnrepresentableTimeoutBeforeDispatch(t *testing.T) {
	limit := int64((1<<63 - 1) / time.Millisecond)
	for _, test := range []struct {
		name    string
		timeout any
		valid   bool
	}{
		{"representation-limit", limit, true}, {"json-integer", json.Number("6e5"), true},
		{"overflow", limit + 1, false}, {"int64-overflow", json.Number("9223372036854775808"), false}, {"zero", 0, false}, {"negative", -1, false}, {"fraction", 1.5, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			a, p, h := rawActFixture(t, rawActApplied)
			input, err := a.Input(context.Background(), "w", h.HoldID, "", "numeric-act", "act", rawActParams(test.timeout), "")
			if test.valid {
				if err != nil || !contracts.CompletedInput(input) || p.requests.Load() != 1 {
					t.Fatal("representable timeout rejected", test.timeout, input, err)
				}
			} else if err == nil || err.Error() != "INVALID_INPUT_PARAMETERS" || input.InputID != "" || p.dispatches.Load() != 0 || a.Store.DispatchError() != nil {
				t.Fatal("invalid timeout reached Act admission", test.timeout, input, err)
			}
		})
	}
}
