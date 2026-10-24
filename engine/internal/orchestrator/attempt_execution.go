package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// WebView transports retain the run as their authority owner, while their
// lifetime and closure receipts belong to exactly one attempt on one device.
func attemptCleanupResource(r contracts.Run, a contracts.Attempt, resource contracts.ResourceClosure) bool {
	return resource.OwnerID == a.AttemptID ||
		strings.HasPrefix(resource.Kind, "webview_") && resource.OwnerScope == "run" &&
			resource.OwnerID == r.RunID && resource.DeviceID == a.DeviceID && resource.Metadata["attemptId"] == a.AttemptID
}

func (o *Orchestrator) runAttempt(ctx context.Context, r contracts.Run, def workersup.Definition, t workersup.ManifestTest, d contracts.Device, h contracts.Hold, networkSession string, index int) contracts.Attempt {
	obs, definitionErr := obligations(t)
	a := contracts.Attempt{AttemptID: store.ID("attempt"), RunID: r.RunID, TestID: t.TestID, DeviceID: d.DeviceID, Index: int64(index), HoldID: h.HoldID, EpochAtStart: h.Epoch, Lifecycle: "running", Checks: []contracts.CheckResult{}, Obligations: obs, Inputs: []contracts.NativeInput{}, Cleanup: []contracts.ResourceClosure{}, EvidenceRefs: []string{}, EvidenceComplete: true, StartedAt: store.Now(), DefinitionHash: def.DefinitionHash}
	for _, v := range obs {
		strength := v.SourceStrength
		if strength == "" {
			strength = defaultStrength(v.Source)
		}
		a.Checks = append(a.Checks, contracts.CheckResult{ObligationID: v.ObligationID, Required: v.Required, Source: v.Source, SourceStrength: strength, Method: "deterministic", Status: "not_run", EvidenceRefs: []string{}})
	}
	if definitionErr != nil {
		a.Lifecycle = "definition_mismatch"
	}
	// Registration is atomic with the parent run, before network activation, tokens or worker launch.
	if err := o.registerAttempt(ctx, r, a); err != nil {
		if ctx.Err() != nil || cancelledRegistration(err) {
			a.Lifecycle = "cancelled"
			a.Verdict = Verdict(a)
			return a
		}
		return failedAttempt(a, "attempt_registration_failed")
	}
	if ctx.Err() != nil {
		a.Lifecycle = "cancelled"
	}
	if a.Lifecycle == "running" && (requiresNetwork(t) || t.Options.Network.Scope != "") && networkSession == "" {
		a.Lifecycle = "prepare_failed"
	}
	if a.Lifecycle == "running" && networkSession != "" {
		rules, err := networkRules(ctx, def, t)
		if err != nil {
			a.Lifecycle = "prepare_failed"
		} else {
			binding, activateErr := o.Net.ActivateRun(ctx, r.WorkspaceID, d.DeviceID, r.RunID, networkSession, a.AttemptID, contracts.NetworkEndpointClient{AppID: frozenApp(def, d.Platform), DefinitionHash: def.DefinitionHash, ClientGeneration: h.Epoch}, t.Options.Network.Scope, rules)
			if activateErr != nil {
				a.Lifecycle = "prepare_failed"
			} else {
				a.BindingID = binding.BindingID
			}
		}
	}
	if err := o.Store.Put(context.Background(), "attempt", a.AttemptID, r.WorkspaceID, a); err != nil {
		return failedAttempt(a, "attempt_preparation_not_durable")
	}
	if a.Lifecycle == "running" {
		token, err := o.Auth.Attempt(ctx, a.AttemptID, r.WorkspaceID)
		if err != nil {
			a.Lifecycle = "prepare_failed"
		} else {
			timeout := time.Duration(t.Options.TimeoutMs) * time.Millisecond
			if timeout <= 0 {
				a.Lifecycle = "definition_mismatch"
			} else {
				result, executeErr := o.Workers.ExecuteAttempt(ctx, def, t.TestID, a.AttemptID, token, timeout)
				failures, failureErr := authorFailures(result)
				a.AuthorFailures = failures
				switch {
				case ctx.Err() != nil:
					a.Lifecycle = "cancelled"
				case errors.Is(executeErr, workersup.ErrWorkerTimedOut):
					a.Lifecycle = "timed_out"
				case failureErr != nil:
					a.Lifecycle = "author_error"
				case executeErr != nil:
					a.Lifecycle = "author_error"
					if executeErr.Error() == "DEFINITION_MISMATCH" || executeErr.Error() == "DEFINITION_RUNTIME_MISMATCH" || result != nil && result["error"] == "DEFINITION_MISMATCH" {
						a.Lifecycle = "definition_mismatch"
					}
				case len(failures) > 0:
					a.Lifecycle = "author_error"
				default:
					a.Lifecycle = "completed"
				}
			}
		}
	}
	return o.finishAttempt(r, def, t, d, h, a)
}

func authorFailures(result map[string]any) ([]contracts.AuthorFailure, error) {
	if result == nil || result["failures"] == nil {
		return nil, nil
	}
	raw, err := json.Marshal(result["failures"])
	if err != nil {
		return nil, errors.New("AUTHOR_FAILURES_INVALID")
	}
	var entries []json.RawMessage
	if err := contracts.DecodeJSON(raw, &entries); err != nil || len(entries) > 1024 {
		return nil, errors.New("AUTHOR_FAILURES_INVALID")
	}
	for _, entry := range entries {
		if err := contracts.Validate("AuthorFailure", entry); err != nil {
			return nil, errors.New("AUTHOR_FAILURES_INVALID")
		}
	}
	var failures []contracts.AuthorFailure
	if err := contracts.DecodeJSON(raw, &failures); err != nil {
		return nil, errors.New("AUTHOR_FAILURES_INVALID")
	}
	return failures, nil
}

func (o *Orchestrator) finishAttempt(r contracts.Run, def workersup.Definition, t workersup.ManifestTest, d contracts.Device, h contracts.Hold, a contracts.Attempt) contracts.Attempt {
	defer o.clearAgentModel(a.AttemptID)
	// The durable source record remains critical until credentials and all
	// already-accepted handlers are closed. Read that receipt with the facts below.
	if err := o.retireAttemptOperations(context.Background(), r.WorkspaceID, a); err != nil && o.Store.DispatchError() != nil {
		return failedAttempt(a, "attempt_producer_closure_not_durable")
	}
	if err := o.Net.CloseAttempt(context.Background(), r.WorkspaceID, r.NetworkSessions[a.DeviceID], a.DeviceID, r.RunID, a.AttemptID); err != nil {
		a.EvidenceComplete = false
	}
	var recorded contracts.Attempt
	revision, readErr := o.Store.Get(context.Background(), "attempt", a.AttemptID, &recorded)
	if readErr != nil {
		return failedAttempt(a, "attempt_facts_unavailable")
	}
	if recorded.SealedAt != "" {
		return recorded
	}
	a.Checks = recorded.Checks
	a.Attachments = recorded.Attachments
	a.EvidenceRefs = recorded.EvidenceRefs
	a.EvidenceComplete = a.EvidenceComplete && recorded.EvidenceComplete
	resources, err := o.Store.ListOwned(context.Background(), "closure", r.WorkspaceID, a.AttemptID, r.RunID)
	if err != nil {
		a.EvidenceComplete = false
	} else {
		for _, raw := range resources {
			var resource contracts.ResourceClosure
			if e := json.Unmarshal(raw, &resource); e != nil {
				a.EvidenceComplete = false
				continue
			}
			if attemptCleanupResource(r, a, resource) {
				a.Cleanup = append(a.Cleanup, resource)
			}
		}
	}
	if mode := t.Options.Reset[d.Platform]; mode != "" && a.Lifecycle != "cancelled" && a.Lifecycle != "prepare_failed" && o.Store.DispatchError() == nil {
		resetCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		inputID := store.ID("reset")
		input, resetErr := o.Authority.Input(resetCtx, r.WorkspaceID, h.HoldID, a.AttemptID, inputID, "reset", map[string]any{"mode": mode, "artifact": resetArtifact(o, def, d), "app": frozenApp(def, d.Platform)}, "")
		cancel()
		if resetErr == nil && input.Settlement == "settled_ok" {
			a.ResetReceipt = input.InputID
		} else {
			// The native input ledger owns any uncertain reset producer. This
			// separate reset obligation must not invent another control owner.
			a.Cleanup = append(a.Cleanup, contracts.ResourceClosure{ResourceID: inputID + ":reset", Kind: "device_reset", OwnerScope: "attempt", OwnerID: a.AttemptID, DeviceID: a.DeviceID, Critical: false, RequiredForVerdict: true, Status: "unresolved", Reason: "managed reset did not produce a settled successful receipt", Metadata: map[string]any{"inputId": inputID}})
		}
	}
	// The reset belongs to this attempt even when its completion is uncertain.
	// Snapshot after reset, so the sealed verdict and retry admission see the
	// same actual native-input facts instead of dropping the final operation.
	inputs, err := o.Authority.Inputs(context.Background(), r.RunID)
	if err != nil {
		a.EvidenceComplete = false
	} else {
		a.Inputs = []contracts.NativeInput{}
		for _, input := range inputs {
			if input.AttemptID == a.AttemptID {
				a.Inputs = append(a.Inputs, input)
			}
		}
	}
	a.FinishedAt = store.Now()
	a.SealedAt = a.FinishedAt
	a.Verdict = Verdict(a)
	if err = o.Store.Batch(context.Background(), []store.Doc{{Kind: "attempt", ID: a.AttemptID, Workspace: r.WorkspaceID, Value: a, Expected: &revision}}, "attempt.sealed", a.AttemptID, nil); err != nil {
		return failedAttempt(a, "attempt_seal_failed")
	}
	return a
}

func cancelledRegistration(err error) bool {
	return errors.Is(err, context.Canceled) || err != nil && (err.Error() == "RUN_CANCELLED" || err.Error() == "RUN_DEVICE_CANCELLED")
}
