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
	return p.Provider.Execute(ctx, d, command)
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
func TestNativeActionCarriesTheRetainedTargetAndGuardToTheExecutor(t *testing.T) {
	a, p, h := compoundFixture(t)
	ctx := context.Background()
	outcome, err := a.ActionNative(ctx, "w", h.HoldID, "", tapRequest("click"))
	requireNativeOutcome(t, outcome, err, "succeeded")
	if p.candidates.Load() != 0 || p.full.Load() != 1 || len(p.inputs()) != 1 || len(outcome.ObservationRefs) != 1 || len(outcome.EvidenceRefs) != 1 || len(outcome.InputRefs) != 1 {
		t.Fatal("retained readiness repeated a native read or input", p.candidates.Load(), p.full.Load(), outcome, p.inputs())
	}
	var observation contracts.Observation
	if _, err := a.Store.Get(ctx, "observation", outcome.ObservationID, &observation); err != nil {
		t.Fatal(err)
	}
	if observation.Projection != contracts.ObserveTree || observation.ScreenshotRef != "" {
		t.Fatal("semantic action requested pixels", observation)
	}
	command := p.inputs()[0]
	if command.Observation.CaptureSeq != observation.CaptureSeq || command.RequestID != outcome.InputRefs[0] {
		t.Fatal("input borrowed candidate capture", command, observation)
	}
	if command.TargetGuard.Kind != "selector" || !reflect.DeepEqual(command.TargetGuard.Fields, []string{"id"}) {
		t.Fatal("resolved native ID lost the original selector intent", command.TargetGuard)
	}
	before := p.full.Load()
	duplicate, err := a.ActionNative(ctx, "w", h.HoldID, "", tapRequest("click"))
	requireNativeOutcome(t, duplicate, err, "succeeded")
	if !reflect.DeepEqual(outcome, duplicate) || p.full.Load() != before || p.full.Load() != 1 || len(p.inputs()) != 1 {
		t.Fatal("duplicate resumed native execution", duplicate)
	}
	conflict := tapRequest("click")
	conflict.Selector = map[string]any{"id": "save"}
	if _, err := a.ActionNative(ctx, "w", h.HoldID, "", conflict); err == nil || err.Error() != "NATIVE_OPERATION_ID_CONFLICT" {
		t.Fatal("changed request reused journal", err)
	}
}

func TestNativeActionResolvesAgainOnlyAfterConfirmedStaleTargetRejection(t *testing.T) {
	a, p, h := compoundFixture(t)
	p.reply = func(command contracts.NativeCommand) *contracts.NativeExecutionReply {
		if len(p.inputs()) == 1 {
			return &contracts.NativeExecutionReply{RequestID: command.RequestID, SessionID: command.SessionID, Status: "rejected", Code: "NATIVE_TARGET_CHANGED"}
		}
		return nil
	}
	outcome, err := a.ActionNative(context.Background(), "w", h.HoldID, "", tapRequest("stale-target"))
	requireNativeOutcome(t, outcome, err, "succeeded")
	commands := p.inputs()
	if len(commands) != 2 || len(outcome.InputRefs) != 2 || p.full.Load() != 2 || len(p.Provider.Commands()) != 1 || commands[0].RequestID == commands[1].RequestID || commands[0].Observation.CaptureSeq == commands[1].Observation.CaptureSeq {
		t.Fatal("stale child was replayed or reused its capture", outcome, commands)
	}
	for index, expected := range []string{"rejected_before_effect", "settled_ok"} {
		var input contracts.NativeInput
		if _, err := a.Store.Get(context.Background(), "input", outcome.InputRefs[index], &input); err != nil || input.Settlement != expected {
			t.Fatal("original input history not preserved", input, err)
		}
	}
}

func TestNativeActionNeverRepeatsFailedOrInterruptedSDKCalls(t *testing.T) {
	for _, status := range []string{"failed", "interrupted", "rejected"} {
		t.Run(status, func(t *testing.T) {
			a, p, h := compoundFixture(t)
			p.reply = func(command contracts.NativeCommand) *contracts.NativeExecutionReply {
				code := "NATIVE_TARGET_CHANGED"
				if status == "rejected" {
					code = "OPERATION_UNSUPPORTED"
				}
				return &contracts.NativeExecutionReply{RequestID: command.RequestID, SessionID: command.SessionID, Status: status, Code: code}
			}
			outcome, _ := a.ActionNative(context.Background(), "w", h.HoldID, "", tapRequest("no-repeat-"+status))
			if outcome.Status == "succeeded" || len(p.inputs()) != 1 || p.full.Load() != 1 {
				t.Fatal("SDK work was repeated", outcome, p.inputs())
			}
		})
	}
}

func TestNativeActionFailureUsesActualEffectsAndOriginalCause(t *testing.T) {
	for _, scenario := range []struct {
		name, reply, code, outcome string
		partial                    bool
	}{
		{"rejected", "rejected", "OPERATION_UNSUPPORTED", "failed", false},
		{"failed-without-effect", "failed", "SDK_OPERATION_FAILED", "failed", false},
		{"failed-after-effect", "failed", "TEXT_READBACK_FAILED", "partial", true},
		{"not-connected", "", "NATIVE_REQUEST_NOT_SENT", "failed", false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			p.reply = func(command contracts.NativeCommand) *contracts.NativeExecutionReply {
				if scenario.reply == "" {
					return nil
				}
				return &contracts.NativeExecutionReply{RequestID: command.RequestID, SessionID: command.SessionID,
					Status: scenario.reply, Code: scenario.code, Partial: scenario.partial}
			}
			p.input = func(contracts.NativeCommand) error {
				return &providers.TransportError{Written: false, Cause: errors.New("carrier absent before write")}
			}
			result, err := a.ActionNative(context.Background(), "w", hold.HoldID, "", tapRequest(scenario.name))
			requireNativeOutcome(t, result, err, scenario.outcome)
			if result.Code != scenario.code || len(result.InputRefs) != 1 || len(p.inputs()) != 1 {
				t.Fatal("input cause was erased or failed input was replayed", result, p.inputs())
			}
			device := capturedDevice(t, a, context.Background(), hold.DeviceID)
			if device.Fenced || device.ActiveInputID != "" {
				t.Fatal("a conclusively ended input made the device unavailable", device)
			}
		})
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

func TestNativeTargetChangesKeepTheOriginalActionabilityDeadline(t *testing.T) {
	a, p, h := compoundFixture(t)
	var deadline time.Time
	p.fullRead = func(ctx context.Context, _ int, _ *providers.RawObservation) error {
		current, ok := ctx.Deadline()
		if !ok {
			t.Fatal("actionability has no deadline")
		}
		if deadline.IsZero() {
			deadline = current
		} else if current.After(deadline) {
			t.Fatal("stale target renewed the budget")
		}
		return nil
	}
	p.reply = func(command contracts.NativeCommand) *contracts.NativeExecutionReply {
		return &contracts.NativeExecutionReply{RequestID: command.RequestID, SessionID: command.SessionID, Status: "rejected", Code: "NATIVE_TARGET_CHANGED"}
	}
	request := tapRequest("continuously-changing-target")
	request.TimeoutMs = 650
	outcome, _ := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
	if outcome.Status != "failed" || outcome.Code != "NATIVE_OPERATION_TIMEOUT" || len(p.inputs()) == 0 || len(p.Provider.Commands()) != 0 {
		t.Fatal("changing targets executed SDK input or escaped their budget", outcome, p.inputs())
	}
}
func TestNativeConcurrentOperationIsQueryAndCrashDoesNotResume(t *testing.T) {
	a, p, h := compoundFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	p.fullRead = func(ctx context.Context, call int, _ *providers.RawObservation) error {
		if call == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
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
	if p.candidates.Load() != 0 || p.full.Load() != 1 || len(p.inputs()) != 0 {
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
func TestNativeCheckedNoopIsDurableAndEmptyTypeRemainsOriginal(t *testing.T) {
	a, p, h := compoundFixture(t)
	p.fullRead = func(_ context.Context, _ int, c *providers.RawObservation) error {
		c.Tree[0].Checked = boolRef(true)
		return nil
	}
	p.capture = func(_ int, c *providers.RawObservation) { c.Tree[0].Checked = boolRef(true) }
	outcome, err := a.ActionNative(context.Background(), "w", h.HoldID, "", contracts.NativeActionRequest{OperationID: "checked", Action: "setChecked", Selector: map[string]any{"id": "login"}, Checked: boolRef(true), TimeoutMs: 1000})
	requireNativeOutcome(t, outcome, err, "noop")
	if len(outcome.InputRefs) != 0 || len(p.inputs()) != 0 {
		t.Fatal("no-op minted native input", outcome)
	}
	priorReads := p.full.Load()
	same, err := a.ActionNative(context.Background(), "w", h.HoldID, "", contracts.NativeActionRequest{OperationID: "checked", Action: "setChecked", Selector: map[string]any{"id": "login"}, Checked: boolRef(true), TimeoutMs: 1000})
	requireNativeOutcome(t, same, err, "noop")
	if p.full.Load() != priorReads {
		t.Fatal("no-op query read again")
	}
	for index, text := range []string{"Token=raw; password=raw", ""} {
		outcome, err = a.ActionNative(context.Background(), "w", h.HoldID, "", contracts.NativeActionRequest{OperationID: "type" + strconv.Itoa(index), Action: "type", Selector: map[string]any{"id": "username"}, Text: text, Replace: boolRef(true), TimeoutMs: 1000})
		requireNativeOutcome(t, outcome, err, "succeeded")
		command := p.inputs()[index]
		if command.Params["text"] != text {
			t.Fatal("input modified original text", command)
		}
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
			outcome, err := a.ActionNative(ctx, "w", h.HoldID, "", request)
			requireNativeOutcome(t, outcome, err, "failed")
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
func TestNativeGeometrySamplesRequireNewSequenceAndCurrentTargetFacts(t *testing.T) {
	for _, mode := range []string{"duplicate", "regressed", "conflict", "changing-final", "changing-caption", "moving-target"} {
		t.Run(mode, func(t *testing.T) {
			a, p, h := compoundFixture(t)
			device, err := a.Device(context.Background(), h.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			capability := device.Capabilities["tap"]
			capability.Operation = "pinch"
			device.Capabilities["pinch"] = capability
			if err := a.Store.Put(context.Background(), "device", device.DeviceID, "", device); err != nil {
				t.Fatal(err)
			}

			p.candidate = func(_ context.Context, _ int, c *contracts.NativeCandidate) error {
				switch mode {
				case "duplicate", "conflict":
					c.CaptureSeq = "1"
				case "regressed":
					c.CaptureSeq = "9007199254740993"
				case "moving-target":
					c.Tree[0].Bounds = []int64{21, 40, 300, 90}
				}
				return nil
			}
			p.fullRead = func(_ context.Context, call int, c *providers.RawObservation) error {
				switch mode {
				case "duplicate":
					c.CaptureSeq = "1"
				case "regressed":
					c.CaptureSeq = "9007199254740992"
				case "conflict":
					c.CaptureSeq = "1"
					if call >= 1 {
						c.Tree[0].Text = "conflicting same frame"
					}
				case "moving-target":
				}
				return nil
			}
			p.capture = func(call int, c *providers.RawObservation) {
				if mode == "changing-final" && call == 1 {
					c.Tree[0].Bounds = []int64{21, 40, 300, 90}
				}
				if mode == "changing-caption" && call == 1 {
					c.Tree[0].Text = "changed in final full capture"
				}
			}
			request := tapRequest(mode)
			request.Action, request.Scale = "pinch", 2
			request.TimeoutMs = 650
			if mode == "changing-final" || mode == "changing-caption" || mode == "moving-target" {
				// These cases prove current target facts and capture ordering,
				// not a wall-clock performance target for real evidence writes.
				// Use the product budget; deadline/cancel cases are separate.
				request.TimeoutMs = 0
			}
			outcome, err := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
			if mode == "changing-final" || mode == "changing-caption" || mode == "moving-target" {
				requireNativeOutcome(t, outcome, err, "succeeded")
				expected := int32(3)
				if mode == "changing-caption" {
					expected = 1
				}
				if mode == "moving-target" {
					expected = 2
				}
				if p.full.Load() != expected || len(p.inputs()) != 1 {
					t.Fatal(outcome, p.full.Load(), len(p.inputs()))
				}
			} else {
				requireNativeOutcome(t, outcome, err, "failed")
				code := map[string]string{"duplicate": "NATIVE_OPERATION_TIMEOUT", "regressed": "ACTIONABILITY_CAPTURE_REGRESSED", "conflict": "ACTIONABILITY_CAPTURE_CONFLICT"}[mode]
				if outcome.Code != code {
					t.Fatal("capture error became an unrelated wait failure", outcome.Code, code)
				}
				if len(p.inputs()) != 0 {
					t.Fatal("unstable target dispatched")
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
	outcome, err := a.ActionNative(ctx, "w", h.HoldID, "", tapRequest("no-adoption"))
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
			outcome, err := a.ActionNative(context.Background(), "w", h.HoldID, "", tapRequest(mode))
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
	result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", tapRequest("failed-frame"))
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

func TestSemanticContainerScrollUsesCurrentClippedIntegerGeometry(t *testing.T) {
	a, p, h := compoundFixture(t)
	mutate := func(nodes []contracts.UINode) {
		nodes[0].Bounds = []int64{21, 41, 300, 142}
		nodes[0].Scrollable = boolRef(true)
	}
	p.fullRead = func(_ context.Context, _ int, c *providers.RawObservation) error { mutate(c.Tree); return nil }
	p.capture = func(_ int, c *providers.RawObservation) { mutate(c.Tree) }
	outcome, err := a.ActionNative(context.Background(), "w", h.HoldID, "", contracts.NativeActionRequest{OperationID: "scroll-once", Action: "scroll", Selector: map[string]any{"id": "login"}, Direction: "up", TimeoutMs: 2000})
	requireNativeOutcome(t, outcome, err, "succeeded")
	commands := p.inputs()
	if len(commands) != 1 || commands[0].Operation != "swipe" {
		t.Fatal(commands)
	}
	from, fromOK := commands[0].Params["from"].([]int64)
	to, toOK := commands[0].Params["to"].([]int64)
	if !fromOK || !toOK || from[0] != 160 || from[1] != 122 || to[1] != 61 {
		t.Fatal("odd-size geometry produced fractional or external points", commands[0].Params)
	}
}
