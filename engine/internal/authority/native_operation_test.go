package authority

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

// Scripted native facts exercise real Authority, evidence, journal and input
// settlement. This fixture is not a simulator or hardware acceptance result.
type compoundProvider struct {
	*testdevice.Provider
	candidates, full atomic.Int32
	mu               sync.Mutex
	commands         []contracts.NativeCommand
	candidate        func(context.Context, int, *contracts.NativeCandidate) error
	candidateOptions func(providers.CaptureOptions)
	capture          func(int, *providers.RawObservation)
	captureOptions   func(providers.CaptureOptions)
	fullRead         func(context.Context, int, *providers.RawObservation) error
	input            func(contracts.NativeCommand) error
	reply            func(contracts.NativeCommand) *contracts.NativeExecutionReply
	actExecutor      *rawActProvider
	actResponse      func(contracts.NativeActResult) contracts.NativeActResult
}

func (p *compoundProvider) ObserveCandidate(ctx context.Context, d contracts.Device, options providers.CaptureOptions) (contracts.NativeCandidate, error) {
	call := int(p.candidates.Add(1))
	if p.candidateOptions != nil {
		p.candidateOptions(options)
	}
	candidate, err := p.Provider.ObserveCandidate(ctx, d, options)
	if err == nil {
		candidate.KeyboardVisible = boolRef(false)
		if p.candidate != nil {
			err = p.candidate(ctx, call, &candidate)
		}
	}
	return candidate, err
}
func (p *compoundProvider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	call := int(p.full.Add(1))
	if p.captureOptions != nil {
		p.captureOptions(options)
	}
	observation, err := p.Provider.Observe(ctx, d, projection, options)
	if err != nil {
		return observation, err
	}
	observation.KeyboardVisible = boolRef(false)
	if p.capture != nil {
		p.capture(call, &observation)
	}
	if p.fullRead != nil {
		if err = p.fullRead(ctx, call, &observation); err != nil {
			return observation, err
		}
	}
	var bookends contracts.NativeCaptureEvidence
	if err = contracts.DecodeJSON(observation.Capture, &bookends); err != nil {
		return observation, err
	}
	if projection == contracts.ObserveCombined {
		bookends.PeerTree = observation.Tree
	}
	observation.Capture, err = json.Marshal(bookends)
	return observation, err
}
func (p *compoundProvider) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.mu.Lock()
	p.commands = append(p.commands, command)
	p.mu.Unlock()
	if p.reply != nil {
		if reply := p.reply(command); reply != nil {
			return *reply, nil
		}
	}
	if p.input != nil {
		if err := p.input(command); err != nil {
			return contracts.NativeExecutionReply{}, err
		}
	}
	if command.Operation == "act" && p.actExecutor != nil {
		return p.actExecutor.Execute(ctx, d, command)
	}
	return p.Provider.Execute(ctx, d, command)
}
func (p *compoundProvider) QueryAct(ctx context.Context, d contracts.Device, query contracts.NativeActQuery) (contracts.NativeActQueryResult, error) {
	if p.actExecutor != nil {
		return p.actExecutor.QueryAct(ctx, d, query)
	}
	return p.Provider.QueryAct(ctx, d, query)
}
func (p *compoundProvider) inputs() []contracts.NativeCommand {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]contracts.NativeCommand{}, p.commands...)
}
func boolRef(value bool) *bool { return &value }
func compoundFixture(t *testing.T) (*Authority, *compoundProvider, contracts.Hold) {
	t.Helper()
	a, base, hold := setup(t)
	provider := &compoundProvider{Provider: base}
	a.providers[base.Platform()] = provider
	return a, provider, hold
}
func tapRequest(id string) contracts.NativeActionRequest {
	return contracts.NativeActionRequest{OperationID: id, Action: "tap", Selector: map[string]any{"id": "login"}, TimeoutMs: 2000}
}
func requireNativeOutcome(t *testing.T, outcome contracts.NativeOperationOutcome, err error, status string) {
	t.Helper()
	if err != nil || outcome.Status != status {
		t.Fatalf("outcome=%+v err=%v", outcome, err)
	}
	if err := contracts.Validate("NativeOperationOutcome", outcome); err != nil {
		t.Fatalf("outcome violates canonical contract: %v %+v", err, outcome)
	}
}
func TestNativeInputDiagnosticsPersistWithoutChangingSettlementOrReplaying(t *testing.T) {
	for _, written := range []bool{false, true} {
		t.Run(strconv.FormatBool(written), func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			p.input = func(contracts.NativeCommand) error {
				return &providers.TransportError{Written: written, Cause: errors.New("owned carrier disconnected")}
			}
			ctx := context.Background()
			result, err := a.ActionNative(ctx, "w", hold.HoldID, "", tapRequest("diagnostic"))
			want := "failed"
			settlement := "not_sent"
			if written {
				want, settlement = "interrupted", "interrupted"
			}
			requireNativeOutcome(t, result, err, want)
			var input contracts.NativeInput
			if _, err := a.Store.Get(ctx, "input", result.InputRefs[0], &input); err != nil {
				t.Fatal(err)
			}
			if input.Settlement != settlement || input.Diagnostic.Stage != "dispatch" ||
				!slices.Contains(input.Diagnostic.Causes, "NATIVE_TRANSPORT_FAILED") ||
				!slices.Contains(input.Diagnostic.Causes, "CAUSE_UNAVAILABLE") {
				t.Fatal("native failure lost its original diagnosis or certainty", input)
			}
			if err := contracts.Validate("NativeInput", input); err != nil {
				t.Fatal(err)
			}
			projection, err := a.Operation(ctx, "w", input.InputID)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(projection.Result)
			var projected contracts.NativeInput
			if err != nil || json.Unmarshal(raw, &projected) != nil || !reflect.DeepEqual(input.Diagnostic, projected.Diagnostic) {
				t.Fatal("operation query dropped the saved diagnostic", projection, err)
			}
			fresh := New(a.Store, a.Evidence, []providers.Provider{p})
			again, err := fresh.ActionNative(ctx, "w", hold.HoldID, "", tapRequest("diagnostic"))
			if err != nil || !reflect.DeepEqual(again, result) || len(p.inputs()) != 1 {
				t.Fatal("diagnostic query resumed the original input", again, err)
			}
		})
	}
}

func TestNativeConcurrentOperationIsQueryAndCrashDoesNotResume(t *testing.T) {
	a, p, h := compoundFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	p.input = func(_ contracts.NativeCommand) error {
		close(entered)
		select {
		case <-release:
		case <-time.After(5 * time.Second):
			return errors.New("test input was not released")
		}
		return nil
	}
	done := make(chan contracts.NativeOperationOutcome, 1)
	go func() {
		result, _ := a.ActionNative(context.Background(), "w", h.HoldID, "", tapRequest("concurrent"))
		done <- result
	}()
	<-entered
	queried, err := a.ActionNative(context.Background(), "w", h.HoldID, "", tapRequest("concurrent"))
	requireNativeOutcome(t, queried, err, "running")
	if p.candidates.Load() != 0 || p.full.Load() != 0 || len(p.inputs()) != 1 {
		t.Fatal("concurrent operation acquired another source")
	}
	close(release)
	requireNativeOutcome(t, <-done, nil, "succeeded")
	// A persisted unfinished operation remains a query after a new Authority is
	// constructed. It does not read, infer completion, or resume the next child.
	request := tapRequest("crash")
	value, _ := actionRequestValue(request)
	operation, _, err := a.beginNativeOperation(context.Background(), "w", h.HoldID, "", "action", request.OperationID, value)
	if err != nil || operation == nil {
		t.Fatal(err)
	}
	fresh := New(a.Store, a.Evidence, []providers.Provider{p})
	before := p.full.Load()
	result, err := fresh.ActionNative(context.Background(), "w", h.HoldID, "", request)
	requireNativeOutcome(t, result, err, "running")
	if p.full.Load() != before {
		t.Fatal("restart resumed an unfinished operation")
	}
}
func TestNativeUnknownChildStopsAndDuplicateDoesNotReplay(t *testing.T) {
	a, p, h := compoundFixture(t)
	p.input = func(command contracts.NativeCommand) error { return p.SetInputFault(command.RequestID, "disconnect") }
	outcome, err := a.ActionNative(context.Background(), "w", h.HoldID, "", tapRequest("unknown"))
	requireNativeOutcome(t, outcome, err, "interrupted")
	if outcome.Code != "NATIVE_EXECUTION_INTERRUPTED" || len(outcome.InputRefs) != 1 || len(p.inputs()) != 1 {
		t.Fatal(outcome, p.inputs())
	}
	before := p.full.Load()
	again, err := a.ActionNative(context.Background(), "w", h.HoldID, "", tapRequest("unknown"))
	requireNativeOutcome(t, again, err, "interrupted")
	if !reflect.DeepEqual(again, outcome) || p.full.Load() != before || len(p.inputs()) != 1 {
		t.Fatal("UNKNOWN replayed", again)
	}
}
func TestNativeWaitHardFailureBudgetAndCancellation(t *testing.T) {
	for _, mode := range []string{"hard", "untyped-change", "late", "cancel", "missing"} {
		t.Run(mode, func(t *testing.T) {
			a, p, h := compoundFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			p.fullRead = func(read context.Context, _ int, c *providers.RawObservation) error {
				switch mode {
				case "hard":
					return errors.New("transport gone")
				case "untyped-change":
					return errors.New("OBSERVATION_CAPTURE_CHANGED")
				case "late":
					<-read.Done()
					return nil
				case "cancel":
					cancel()
					return read.Err()
				case "missing":
					c.Tree = []contracts.UINode{}
				}
				return nil
			}
			request := tapRequest(mode)
			// Admission and readiness share this budget. A 40 ms deadline can
			// expire in SQLite under the race detector before the scripted read,
			// which says nothing about retrying that read's permanent failure.
			request.TimeoutMs = 2000
			result, err := a.WaitNative(ctx, "w", h.HoldID, "", contracts.NativeWaitRequest{Selector: request.Selector, TimeoutMs: request.TimeoutMs})
			if err == nil {
				t.Fatal("failed native read succeeded", result)
			}
			outcome := contracts.NativeOperationOutcome{Code: nativeFailureCode(err)}
			if len(p.inputs()) != 0 || p.full.Load() < 1 || mode != "missing" && (p.candidates.Load() != 0 || p.full.Load() != 1) {
				t.Fatal("failure retried or input/capture escaped", outcome, p.candidates.Load(), p.full.Load())
			}
			if mode == "late" || mode == "missing" {
				if outcome.Code != "NATIVE_OPERATION_TIMEOUT" {
					t.Fatal(outcome)
				}
			}
		})
	}
}
func TestNativeForeignInputGenerationCannotBeAdopted(t *testing.T) {
	a, p, h := compoundFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	observation, err := a.Observe(ctx, "w", h.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	start, finished := make(chan struct{}), make(chan struct{})
	inputResult := make(chan error, 1)
	go func() {
		defer close(finished)
		select {
		case <-start:
			_, err := a.Input(ctx, "w", h.HoldID, "", "foreign", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, observation.ObsID)
			inputResult <- err
		case <-ctx.Done():
		}
	}()
	defer func() { cancel(); <-finished }()
	p.fullRead = func(_ context.Context, call int, candidate *providers.RawObservation) error {
		// The operation waits for its target while an independent caller queues
		// an input. Never synchronously reenter Authority from a native read.
		candidate.Tree = []contracts.UINode{}
		if call == 2 {
			close(start)
		}
		return nil
	}
	outcome, err := testNativeReadOperation(ctx, a, h, tapRequest("no-adoption"), false)
	requireNativeOutcome(t, outcome, err, "failed")
	select {
	case err := <-inputResult:
		if err != nil {
			t.Fatal("foreign input failed", err)
		}
	case <-ctx.Done():
		t.Fatal("foreign input did not finish", ctx.Err())
	}
	if outcome.Code != "ACTIONABILITY_INPUT_CHANGED" || len(p.inputs()) != 1 || len(outcome.InputRefs) != 0 {
		t.Fatal("operation adopted a foreign generation", outcome, p.inputs())
	}
}
func TestNativePolicyAndConnectionChangesAreTerminal(t *testing.T) {
	for _, mode := range []string{"connection", "cancelled-hold", "scope"} {
		t.Run(mode, func(t *testing.T) {
			a, p, h := compoundFixture(t)
			p.fullRead = func(ctx context.Context, call int, _ *providers.RawObservation) error {
				if call != 1 {
					return nil
				}
				switch mode {
				case "connection":
					d, _ := a.Device(ctx, h.DeviceID)
					d.SessionID = "new"
					return a.Store.Put(ctx, "device", d.DeviceID, "", d)
				case "cancelled-hold":
					hold, _ := a.Hold(ctx, h.HoldID, "w")
					hold.State = "released"
					return a.Store.Put(ctx, "hold", hold.HoldID, "w", hold)
				default:
					w, _, err := a.workspaceSnapshot(ctx, "w")
					if err != nil {
						return err
					}
					w.Apps["android"] = "different.app"
					return a.Store.Put(ctx, "workspace", "w", "w", w)
				}
			}
			outcome, err := testNativeReadOperation(context.Background(), a, h, tapRequest(mode), false)
			requireNativeOutcome(t, outcome, err, "failed")
			if len(p.inputs()) != 0 || p.full.Load() != 1 {
				t.Fatal("changed scope authorized input", outcome)
			}
		})
	}
}
func TestNativeJournalRetainsActualObservationOnFailure(t *testing.T) {
	a, p, h := compoundFixture(t)
	p.capture = func(_ int, c *providers.RawObservation) { c.AppContext = "outside.app" }
	result, err := testNativeReadOperation(context.Background(), a, h, tapRequest("failed-frame"), false)
	requireNativeOutcome(t, result, err, "failed")
	if len(result.ObservationRefs) != 1 || len(result.EvidenceRefs) != 1 || len(result.InputRefs) != 0 {
		t.Fatal("failed actual frame discarded", result)
	}
	var journal contracts.NativeOperationJournal
	if _, err = a.Store.Get(context.Background(), "native_operation", result.OperationID, &journal); err != nil || len(journal.Outcome.EvidenceRefs) != 1 || journal.FinishedAt == "" {
		t.Fatal(journal, err)
	}
	if err = contracts.Validate("NativeOperationJournal", journal); err != nil {
		t.Fatal("journal does not satisfy typed contract", err)
	}
}

// Exercise the retained read kernel directly. Author inputs resolve their
// targets on the device; Wait and Collect still consume this host read kernel.
func testNativeReadOperation(ctx context.Context, a *Authority, h contracts.Hold, request contracts.NativeActionRequest, stable bool) (contracts.NativeOperationOutcome, error) {
	bounded, cancel, err := nativeBudget(ctx, request.TimeoutMs, 30000)
	if err != nil {
		return contracts.NativeOperationOutcome{}, err
	}
	defer cancel()
	n, prior, err := a.beginNativeOperation(bounded, "w", h.HoldID, "", "action", request.OperationID, request)
	if n == nil || err != nil {
		return prior, err
	}
	policy, err := n.scope.readiness([]any{request.Selector})
	if err != nil {
		return n.finish(ctx, "failed", err)
	}
	_, err = n.scope.waitCapture(bounded, stable, policy, func(obs contracts.Observation) (string, bool, error) {
		for _, node := range obs.Tree {
			if node.ID == "login" {
				encoded, err := json.Marshal(node.Bounds)
				return string(encoded), true, err
			}
		}
		return "", false, nil
	})
	if err != nil {
		return n.finish(ctx, "failed", err)
	}
	return n.finish(ctx, "succeeded", nil)
}
func TestNativeRetainedReadRejectsReusedOrRegressedFrames(t *testing.T) {
	for _, mode := range []string{"duplicate", "regressed", "conflict", "moving"} {
		t.Run(mode, func(t *testing.T) {
			a, p, h := compoundFixture(t)
			p.candidate = func(_ context.Context, _ int, c *contracts.NativeCandidate) error {
				if mode != "moving" {
					c.CaptureSeq = "100"
				}
				return nil
			}
			p.fullRead = func(_ context.Context, call int, c *providers.RawObservation) error {
				switch mode {
				case "duplicate":
					c.CaptureSeq = "100"
				case "regressed":
					c.CaptureSeq = "99"
				case "conflict":
					c.CaptureSeq = "100"
					c.Tree[0].Text = "changed"
				case "moving":
					if call == 1 {
						c.Tree[0].Bounds = []int64{21, 40, 300, 90}
					}
				}
				return nil
			}
			request := tapRequest("read-" + mode)
			request.TimeoutMs = 650
			result, err := testNativeReadOperation(context.Background(), a, h, request, true)
			want := "failed"
			if mode == "moving" {
				want = "succeeded"
			}
			requireNativeOutcome(t, result, err, want)
			if mode != "moving" {
				wantCode := map[string]string{"duplicate": "NATIVE_OPERATION_TIMEOUT", "regressed": "ACTIONABILITY_CAPTURE_REGRESSED", "conflict": "ACTIONABILITY_CAPTURE_CONFLICT"}[mode]
				if result.Code != wantCode {
					t.Fatal(result)
				}
			}
			if len(p.inputs()) != 0 {
				t.Fatal("retained read admitted input")
			}
		})
	}
}
