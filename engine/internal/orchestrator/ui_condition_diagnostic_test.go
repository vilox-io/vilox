package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

type uiConditionDiagnostic struct {
	DiagnosticOnly bool  `json:"diagnosticOnly"`
	SourceCurrent  *bool `json:"sourceCurrent"`
	AttemptID      string
	ObservedAt     string
	Source         struct {
		CaptureSeq, CapturedAt string
		Tree                   []contracts.UINode
	}
	ReadError struct {
		Code, FinishedAt string
		Causes           []string
	}
	SourceInvalidated struct{ Code, At string }
}

func readUIConditionDiagnostic(t *testing.T, o *Orchestrator, ref, sequence string) uiConditionDiagnostic {
	t.Helper()
	body, item, release, err := o.Evidence.ReadOwned(t.Context(), ref, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var proof uiConditionDiagnostic
	if err := json.Unmarshal(body, &proof); err != nil {
		t.Fatal(err)
	}
	captured, captureErr := time.Parse(time.RFC3339Nano, proof.Source.CapturedAt)
	failed, failureErr := time.Parse(time.RFC3339Nano, proof.ReadError.FinishedAt)
	if item.Kind != "native-condition" || !proof.DiagnosticOnly || proof.SourceCurrent == nil || *proof.SourceCurrent || proof.Source.CaptureSeq != sequence || proof.ObservedAt != proof.Source.CapturedAt || len(proof.Source.Tree) == 0 || captureErr != nil || failureErr != nil || !captured.Before(failed) {
		t.Fatal("check diagnostic did not preserve historical sample identity/time", proof, captureErr, failureErr)
	}
	return proof
}

func TestUIConditionDiagnosticRetainsReadHistoryWithoutChangingCheckContract(t *testing.T) {
	for _, mode := range []string{"deadline", "cancelled", "read-failed", "success"} {
		t.Run(mode, func(t *testing.T) {
			o, p, attempt := waitingAttempt(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			private := errors.New("original private native tree failure")
			text := strings.Repeat("界", 2000)
			p.decorateCandidate = func(call int, state *contracts.NativeCandidate) {
				state.Tree[1].Text = text
				if mode == "success" && call == 3 {
					state.Tree[1].Text = "expected current value"
				}
			}
			p.read = func(read context.Context, call int) error {
				if call < 3 || mode == "success" {
					return nil
				}
				switch mode {
				case "cancelled":
					cancel()
					return read.Err()
				case "read-failed":
					return private
				default:
					<-read.Done()
					return read.Err()
				}
			}
			params := waitingParams("check.ui")
			params["matcher"], params["expected"], params["timeoutMs"] = "text", "expected current value", 1000
			value, err := waitingOp(ctx, o, attempt, "check.ui", params)
			if mode == "cancelled" {
				if !errors.Is(err, context.Canceled) {
					t.Fatal("caller cancellation was converted to a verdict", value, err)
				}
			} else if err != nil {
				t.Fatal("check changed its established result/error contract", value, err)
			}
			var stored contracts.Attempt
			if _, err := o.Store.GetInWorkspace(t.Context(), "attempt", attempt.AttemptID, "w", &stored); err != nil {
				t.Fatal(err)
			}
			if p.reads.Load() != 3 || p.inputs.Load() != 0 || len(stored.EvidenceRefs) == 0 {
				t.Fatal("diagnostic retried a read/input or did not enter the owning attempt", p.reads.Load(), p.inputs.Load(), stored.EvidenceRefs)
			}
			if mode == "cancelled" {
				if stored.Checks[0].Status != "not_run" || len(stored.Checks[0].EvidenceRefs) != 0 {
					t.Fatal("cancelled check was recorded", stored.Checks)
				}
			} else {
				want := "unverified"
				if mode == "success" {
					want = "pass"
				} else if mode == "deadline" {
					want = "fail"
				}
				check := value.(contracts.CheckResult)
				if check.Status != want || len(check.EvidenceRefs) != 1 || !slices.Contains(stored.EvidenceRefs, check.EvidenceRefs[0]) || !slices.Equal(check.EvidenceRefs, stored.Checks[0].EvidenceRefs) || stored.Checks[0].Status != want || strings.Contains(check.Message, private.Error()) {
					t.Fatal("historical state changed the verdict or check discarded its source", check, stored.Checks)
				}
			}
			ref := stored.EvidenceRefs[0]
			if mode == "success" {
				body, _, release, err := o.Evidence.ReadOwned(t.Context(), ref, "w")
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				var proof uiConditionDiagnostic
				if json.Unmarshal(body, &proof) != nil || proof.DiagnosticOnly || proof.Source.CaptureSeq != p.sequences[2] || proof.Source.Tree[1].Text != "expected current value" || proof.ReadError.Code != "" {
					t.Fatal("successful condition no longer uses the actual current sample", proof)
				}
			} else {
				proof := readUIConditionDiagnostic(t, o, ref, p.sequences[1])
				cause := private.Error()
				if mode == "deadline" {
					cause = context.DeadlineExceeded.Error()
				} else if mode == "cancelled" {
					cause = context.Canceled.Error()
				}
				if proof.AttemptID != attempt.AttemptID || proof.Source.Tree[1].Text != text || !slices.Contains(proof.ReadError.Causes, cause) {
					t.Fatal("diagnostic lost original tree/error/attempt identity", proof)
				}
			}
			observations, err := o.Store.List(t.Context(), "observation", "w")
			if err != nil || len(observations) != 0 {
				t.Fatal("condition history granted input observation permission", len(observations), err)
			}
		})
	}
}

func TestUIConditionDiagnosticPreservesReadErrorWhenAttemptEvidenceCannotAttach(t *testing.T) {
	o, p, attempt := waitingAttempt(t)
	private := errors.New("native failure before evidence attachment")
	p.read = func(_ context.Context, call int) error {
		if call == 1 {
			return nil
		}
		var stored contracts.Attempt
		if _, err := o.Store.GetInWorkspace(t.Context(), "attempt", attempt.AttemptID, "w", &stored); err != nil {
			t.Fatal(err)
		}
		stored.SealedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if err := o.Store.Put(t.Context(), "attempt", attempt.AttemptID, "w", stored); err != nil {
			t.Fatal(err)
		}
		return private
	}
	params := waitingParams("check.ui")
	params["matcher"], params["expected"] = "text", "not captured"
	_, err := waitingOp(t.Context(), o, attempt, "check.ui", params)
	if !errors.Is(err, private) || !strings.Contains(err.Error(), "ATTEMPT_SEALED") || p.reads.Load() != 2 || p.inputs.Load() != 0 {
		t.Fatal("attempt attachment error replaced the native failure or retried a capture", err, p.reads.Load(), p.inputs.Load())
	}
}
