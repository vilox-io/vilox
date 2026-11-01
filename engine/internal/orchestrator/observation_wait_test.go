package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// Exercise the consumer through real Authority capture validation and evidence
// publication. These controlled reads are not simulator/device acceptance.
type waitingObservationProvider struct {
	providers.Provider
	reads, inputs     atomic.Int32
	read              func(context.Context, int) error
	decorate          func(int, *providers.RawObservation)
	decorateCandidate func(int, *contracts.NativeCandidate)
	sequences         []string
}

func (p *waitingObservationProvider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	call := int(p.reads.Add(1))
	if p.read != nil {
		if err := p.read(ctx, call); err != nil {
			return providers.RawObservation{}, err
		}
	}
	observation, err := p.Provider.Observe(ctx, d, projection, options)
	if err == nil {
		if p.decorate != nil {
			p.decorate(call, &observation)
		}
		p.sequences = append(p.sequences, observation.CaptureSeq)
	}
	return observation, err
}

func (p *waitingObservationProvider) ObserveCandidate(ctx context.Context, d contracts.Device, options providers.CaptureOptions) (contracts.NativeCandidate, error) {
	call := int(p.reads.Add(1))
	if p.read != nil {
		if err := p.read(ctx, call); err != nil {
			return contracts.NativeCandidate{}, err
		}
	}
	value, err := p.Provider.ObserveCandidate(ctx, d, options)
	if err == nil {
		if p.decorateCandidate != nil {
			p.decorateCandidate(call, &value)
		}
		p.sequences = append(p.sequences, value.CaptureSeq)
	}
	return value, err
}

func (p *waitingObservationProvider) Execute(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.inputs.Add(1)
	return p.Provider.Execute(ctx, d, c)
}

func waitingAttempt(t *testing.T) (*Orchestrator, *waitingObservationProvider, contracts.Attempt) {
	t.Helper()
	o, base, attempt := scopedAttempt(t, "hierarchical")
	p := &waitingObservationProvider{Provider: base}
	o.Authority = authority.New(o.Store, o.Evidence, []providers.Provider{p})
	return o, p, attempt
}

func waitingNativeError(t *testing.T, code string) error {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		status := http.StatusInternalServerError
		if code == "NATIVE_OBSERVATION_CAPTURE_CHANGED" {
			status = http.StatusConflict
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(contracts.NativeReadError{Method: "observe", Code: code})
	}))
	defer server.Close()
	agent, err := providers.NewAgent(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close(context.Background())
	err = agent.Call(context.Background(), "observe", map[string]any{}, &providers.RawObservation{})
	if providers.NativeReadFailureCode(err) != code {
		t.Fatal("fixture did not produce the typed native failure", err)
	}
	return err
}

func waitingParams(operation string) map[string]any {
	p := map[string]any{"selector": map[string]any{"id": "outside"}, "timeoutMs": 30000}
	if operation == "check.ui" {
		p["matcher"], p["obligationId"] = "visible", "subject"
	}
	return p
}

func waitingOp(ctx context.Context, o *Orchestrator, a contracts.Attempt, operation string, p map[string]any) (any, error) {
	principal := authz.Principal{Kind: "worker", AttemptID: a.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
	return o.Op(ctx, principal, "w", a.AttemptID, operation, p)
}

func TestObservationWaitResamplesOnlyChangedCaptureAndPublishesNewFrame(t *testing.T) {
	changed := waitingNativeError(t, "NATIVE_OBSERVATION_CAPTURE_CHANGED")
	for _, operation := range []string{"wait", "check.ui"} {
		t.Run(operation, func(t *testing.T) {
			o, p, attempt := waitingAttempt(t)
			p.read = func(_ context.Context, call int) error {
				if call <= contracts.ObservationCaptureAttempts {
					return changed
				}
				return nil
			}
			value, err := waitingOp(context.Background(), o, attempt, operation, waitingParams(operation))
			if err != nil {
				t.Fatal(err)
			}
			if operation == "check.ui" && value.(contracts.CheckResult).Status != "pass" {
				t.Fatal("new stable capture did not satisfy the check", value)
			}
			wantReads := int32(contracts.ObservationCaptureAttempts + 2)
			if operation == "check.ui" {
				wantReads--
			}
			wantSamples := 2
			if operation == "check.ui" {
				wantSamples = 1
			}
			if p.reads.Load() != wantReads || p.inputs.Load() != 0 || len(p.sequences) != wantSamples {
				t.Fatal("changed capture repeated input or did not take a new native capture", p.reads.Load(), p.inputs.Load(), p.sequences)
			}
			rows, err := o.Store.List(context.Background(), "observation", "w")
			if operation == "check.ui" {
				if err != nil || len(rows) != 0 {
					t.Fatal("semantic check created input permission", len(rows), err)
				}
				refs := value.(contracts.CheckResult).EvidenceRefs
				if len(refs) != 1 {
					t.Fatal("check lost its actual native sample", refs)
				}
				body, item, release, err := o.Evidence.ReadOwned(context.Background(), refs[0], "w")
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				var proof struct {
					Source struct {
						CaptureSeq string
						Tree       []contracts.UINode
					}
				}
				if json.Unmarshal(body, &proof) != nil || item.Kind != "native-condition" || proof.Source.CaptureSeq != p.sequences[0] || len(proof.Source.Tree) == 0 {
					t.Fatal("check evidence reused a discarded capture", proof, item)
				}
				return
			}
			if err != nil || len(rows) != 1 {
				t.Fatal("discarded capture published an observation", len(rows), err)
			}
			var observation contracts.Observation
			if err := json.Unmarshal(rows[0], &observation); err != nil || observation.CaptureSeq != p.sequences[len(p.sequences)-1] {
				t.Fatal("result reused a discarded frame", observation, err)
			}
			refs := nonEmptyRefs(observation.TreeRef, observation.ScreenshotRef)
			if operation == "check.ui" {
				refs = value.(contracts.CheckResult).EvidenceRefs
			} else if value.(contracts.Observation).ObsID != observation.ObsID {
				t.Fatal("wait returned a different observation", value)
			}
			for _, ref := range refs {
				if ref != observation.TreeRef && ref != observation.ScreenshotRef {
					t.Fatal("result evidence did not belong to the new frame", refs)
				}
			}
			items, err := o.Store.List(context.Background(), "evidence", "w")
			if err != nil || len(items) != 1 || len(refs) != 1 || observation.ScreenshotRef != "" || observation.Projection != contracts.ObserveTree {
				t.Fatal("changing reads published partial evidence", len(items), refs, err)
			}
		})
	}
}

func TestObservationWaitDoesNotResampleHardFailures(t *testing.T) {
	for _, test := range []struct {
		name, nativeCode, wantCode string
		reads                      int32
	}{
		{"transport", "NATIVE_OBSERVATION_TRANSPORT_FAILED", "OBSERVATION_CONNECTION_INTERRUPTED", 1},
		{"binding", "NATIVE_OBSERVATION_BINDING_FAILED", "OBSERVATION_NATIVE_CAPTURE_FAILED", 1},
		{"untyped-changed", "", "OBSERVATION_NATIVE_CAPTURE_FAILED", 1},
		{"consistency", "", "OBSERVATION_NATIVE_VALIDATION_FAILED", 1},
	} {
		for _, operation := range []string{"wait", "check.ui"} {
			t.Run(test.name+"/"+operation, func(t *testing.T) {
				o, p, attempt := waitingAttempt(t)
				if test.name == "consistency" {
					p.decorateCandidate = func(_ int, candidate *contracts.NativeCandidate) { candidate.TreeStructure = "invalid" }
					p.decorate = func(_ int, observation *providers.RawObservation) {
						var capture contracts.NativeCaptureEvidence
						if err := contracts.DecodeJSON(observation.Capture, &capture); err != nil {
							t.Fatal(err)
						}
						// A semantic read has no pixel bookend. Contradict the
						// requested projection instead of indexing an absent peer.
						capture.Method = "pixels-only-v1"
						var err error
						observation.Capture, err = json.Marshal(capture)
						if err != nil {
							t.Fatal(err)
						}
					}
				} else {
					failure := errors.New("OBSERVATION_CAPTURE_CHANGED")
					if test.nativeCode != "" {
						failure = waitingNativeError(t, test.nativeCode)
					}
					p.read = func(context.Context, int) error { return failure }
				}
				value, err := waitingOp(context.Background(), o, attempt, operation, waitingParams(operation))
				if operation == "wait" {
					if authority.ObservationFailureCode(err) != test.wantCode {
						t.Fatal("hard failure did not preserve its error", value, err)
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					check := value.(contracts.CheckResult)
					if check.Status != "unverified" || check.Message != "observation unavailable: "+test.wantCode || len(check.EvidenceRefs) != 0 {
						t.Fatal("hard failure became an assertion verdict", check)
					}
				}
				if p.reads.Load() != test.reads || p.inputs.Load() != 0 {
					t.Fatal("hard failure was retried or caused input", p.reads.Load(), p.inputs.Load())
				}
			})
		}
	}
}

func TestUIObservationCheckSingleReadWithoutWaitOrWithBoundCapture(t *testing.T) {
	changed := waitingNativeError(t, "NATIVE_OBSERVATION_CAPTURE_CHANGED")
	t.Run("no-timeout", func(t *testing.T) {
		o, p, attempt := waitingAttempt(t)
		p.read = func(context.Context, int) error { return changed }
		params := waitingParams("check.ui")
		delete(params, "timeoutMs")
		value, err := waitingOp(context.Background(), o, attempt, "check.ui", params)
		if err != nil || value.(contracts.CheckResult).Status != "unverified" || p.reads.Load() != int32(contracts.ObservationCaptureAttempts) || p.inputs.Load() != 0 {
			t.Fatal("single read became an implicit wait", value, err, p.reads.Load(), p.inputs.Load())
		}
	})
	for _, id := range []string{"current", "missing"} {
		t.Run("bound/"+id, func(t *testing.T) {
			o, p, attempt := waitingAttempt(t)
			observation, err := o.attemptObservation(context.Background(), "w", attempt, contracts.ObserveCombined)
			if err != nil {
				t.Fatal(err)
			}
			p.read = func(context.Context, int) error { return changed }
			params := waitingParams("check.ui")
			params["observationId"] = observation.ObsID
			want := "pass"
			if id == "missing" {
				params["observationId"], want = "missing", "unverified"
			}
			value, err := waitingOp(context.Background(), o, attempt, "check.ui", params)
			if err != nil || value.(contracts.CheckResult).Status != want || p.reads.Load() != 1 || p.inputs.Load() != 0 {
				t.Fatal("bound check replaced its capture or waited", value, err, p.reads.Load(), p.inputs.Load())
			}
		})
	}
}

func TestObservationWaitDeadlineCoversCaptureAndCannotPassLate(t *testing.T) {
	for _, operation := range []string{"wait", "check.ui"} {
		t.Run(operation, func(t *testing.T) {
			o, p, attempt := waitingAttempt(t)
			p.read = func(ctx context.Context, _ int) error {
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("capture did not receive the operation deadline")
				}
				<-ctx.Done()
				// This fixture intentionally returns a valid capture late, like a
				// native transport whose response races its cancellation.
				return nil
			}
			params := waitingParams(operation)
			params["timeoutMs"] = 250
			value, err := waitingOp(context.Background(), o, attempt, operation, params)
			if operation == "wait" {
				if err == nil || err.Error() != "OBSERVATION_WAIT_TIMEOUT" {
					t.Fatal("late capture satisfied the wait", value, err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				check := value.(contracts.CheckResult)
				if check.Status != "unverified" || len(check.EvidenceRefs) != 0 || check.Message != "observation unavailable: OBSERVATION_TIMEOUT" {
					t.Fatal("late capture became a check verdict", check)
				}
			}
			if p.reads.Load() != 1 || p.inputs.Load() != 0 {
				t.Fatal("deadline triggered another capture or input", p.reads.Load(), p.inputs.Load())
			}
		})
	}
}

func TestObservationWaitCancellationStopsWithoutRecordingCheck(t *testing.T) {
	for _, operation := range []string{"wait", "check.ui"} {
		t.Run(operation, func(t *testing.T) {
			o, p, attempt := waitingAttempt(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			p.read = func(ctx context.Context, _ int) error {
				cancel()
				<-ctx.Done()
				return ctx.Err()
			}
			value, err := waitingOp(ctx, o, attempt, operation, waitingParams(operation))
			if !errors.Is(err, context.Canceled) || p.reads.Load() != 1 || p.inputs.Load() != 0 {
				t.Fatal("cancellation retried or became a verdict", value, err, p.reads.Load(), p.inputs.Load())
			}
			var stored contracts.Attempt
			if _, err := o.Store.Get(context.Background(), "attempt", attempt.AttemptID, &stored); err != nil || stored.Checks[0].Status != "not_run" {
				t.Fatal("cancelled check was recorded", stored.Checks, err)
			}
		})
	}
}

func TestUIObservationCheckDoesNotReuseFrameAfterCaptureChanges(t *testing.T) {
	changed := waitingNativeError(t, "NATIVE_OBSERVATION_CAPTURE_CHANGED")
	o, p, attempt := waitingAttempt(t)
	p.read = func(ctx context.Context, call int) error {
		if call > 1 {
			if call == 2+contracts.ObservationCaptureAttempts {
				<-ctx.Done()
			}
			return changed
		}
		return nil
	}
	params := waitingParams("check.ui")
	params["matcher"], params["expected"], params["timeoutMs"] = "text", "New value", 2000
	value, err := waitingOp(context.Background(), o, attempt, "check.ui", params)
	if err != nil {
		t.Fatal(err)
	}
	check := value.(contracts.CheckResult)
	if check.Status != "unverified" || len(check.EvidenceRefs) != 1 || p.reads.Load() < int32(1+contracts.ObservationCaptureAttempts) || p.inputs.Load() != 0 {
		t.Fatal("changing reads reused the earlier nonmatching frame", check, p.reads.Load(), p.inputs.Load())
	}
	proof := readUIConditionDiagnostic(t, o, check.EvidenceRefs[0], p.sequences[0])
	if proof.SourceInvalidated.Code != "OBSERVATION_CAPTURE_CHANGED" || proof.SourceInvalidated.At == "" {
		t.Fatal("capture change did not invalidate the historical source", proof)
	}
}

func TestNativeAttemptOperationRecordsActualEvidenceOnRejectedPostcondition(t *testing.T) {
	o, p, attempt := waitingAttempt(t)
	params := map[string]any{"operationId": "native-postcondition", "action": "type", "selector": map[string]any{"id": "username"}, "text": "actual value", "replace": true, "timeoutMs": 1000,
		"verify": map[string]any{"kind": "valueEquals", "value": "a different value"}, "capture": "afterTreeDiff"}
	value, err := waitingOp(context.Background(), o, attempt, "native.action", params)
	if err != nil {
		t.Fatal(err)
	}
	result, ok := value.(contracts.NativeOperationOutcome)
	if !ok || result.Status != "partial" || result.Code != "VERIFY_FAILED" || result.Act == nil || result.Act.Effect != "applied" || len(result.EvidenceRefs) != 1 || len(result.InputRefs) != 1 || p.inputs.Load() != 1 {
		t.Fatal(value)
	}
	body, item, release, err := o.Evidence.ReadOwned(context.Background(), result.EvidenceRefs[0], "w")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if item.Kind != "act_tree_diff" || item.AfterInput != result.InputRefs[0] || item.CaptureSeq == "" || !strings.Contains(string(body), "actual value") {
		t.Fatal("failed verification lost its actual executor capture", item, string(body))
	}
	var stored contracts.Attempt
	if _, err = o.Store.Get(context.Background(), "attempt", attempt.AttemptID, &stored); err != nil {
		t.Fatal(err)
	}
	for _, ref := range result.EvidenceRefs {
		found := false
		for _, actual := range stored.EvidenceRefs {
			if actual == ref {
				found = true
			}
		}
		if !found {
			t.Fatal("failed native operation lost actual evidence", stored, result)
		}
	}
	before, inputs := p.reads.Load(), p.inputs.Load()
	again, err := waitingOp(context.Background(), o, attempt, "native.action", params)
	if err != nil || p.reads.Load() != before || p.inputs.Load() != inputs {
		t.Fatal("attempt duplicate resumed", again, err)
	}
}
