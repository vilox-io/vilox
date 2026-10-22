package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"fmt"
	"testing"
)

func TestInputAdmissionRefreshesOnlyUnrelatedOwnerRevisionsBeforeEffect(t *testing.T) {
	for _, mutation := range []string{"other-device-registration", "attempt-check", "cancel", "seal", "definition", "hold", "workspace"} {
		t.Run(mutation, func(t *testing.T) {
			a, p, h, _ := inputScopeFixture(t, nil, nil, inputScopePrimary, true)
			ctx := context.Background()
			var run contracts.Run
			if _, err := a.Store.Get(ctx, "run", h.OwnerID, &run); err != nil {
				t.Fatal(err)
			}
			attempt := contracts.Attempt{AttemptID: "active-attempt", RunID: run.RunID, DeviceID: h.DeviceID, HoldID: h.HoldID, DefinitionHash: run.DefinitionHash, EpochAtStart: h.Epoch}
			if err := a.Store.Put(ctx, "attempt", attempt.AttemptID, "w", attempt); err != nil {
				t.Fatal(err)
			}
			// The first input commit is a deterministic barrier, before any native
			// dispatch. Another device's registration has its real row and run id
			// appended atomically here; other cases change actual grant fields.
			change := ""
			switch mutation {
			case "other-device-registration":
				change = fmt.Sprintf(`INSERT INTO docs(kind,id,workspace,body,revision,created) VALUES('attempt','other-attempt','w','{"attemptId":"other-attempt","runId":%q,"deviceId":"other-device"}',1,'fixture'); UPDATE docs SET body=json_set(body,'$.attemptIds',json('["active-attempt","other-attempt"]')),revision=revision+1 WHERE kind='run' AND id='%s';`, run.RunID, run.RunID)
			case "attempt-check":
				change = `UPDATE docs SET body=json_set(body,'$.evidenceComplete',json('true')),revision=revision+1 WHERE kind='attempt' AND id='active-attempt';`
			case "cancel":
				change = fmt.Sprintf(`UPDATE docs SET body=json_set(body,'$.cancelRequested',json('true')),revision=revision+1 WHERE kind='run' AND id='%s';`, run.RunID)
			case "seal":
				change = `UPDATE docs SET body=json_set(body,'$.sealedAt','fixture-sealed'),revision=revision+1 WHERE kind='attempt' AND id='active-attempt';`
			case "definition":
				change = fmt.Sprintf(`UPDATE docs SET body=json_set(body,'$.definitionHash','other-definition'),revision=revision+1 WHERE kind='run' AND id='%s';`, run.RunID)
			case "hold":
				change = fmt.Sprintf(`UPDATE docs SET body=json_set(body,'$.epoch','changed'),revision=revision+1 WHERE kind='hold' AND id='%s';`, h.HoldID)
			case "workspace":
				change = `UPDATE docs SET body=json_set(body,'$.apps.android','other-app'),revision=revision+1 WHERE kind='workspace' AND id='w';`
			}
			if _, err := a.Store.DB.Exec(`CREATE TRIGGER owner_change_between_input_commits AFTER INSERT ON docs WHEN NEW.kind='input' BEGIN ` + change + ` END;`); err != nil {
				t.Fatal(err)
			}
			input, err := a.Input(ctx, "w", h.HoldID, attempt.AttemptID, "input", "launch", map[string]any{"app": inputScopePrimary}, "")
			benign := mutation == "other-device-registration" || mutation == "attempt-check"
			if benign {
				if err != nil || input.Settlement != "settled_ok" || len(p.commands) != 1 {
					t.Fatal("unrelated concurrent owner update rejected or replayed input", input, err, len(p.commands))
				}
				if mutation == "other-device-registration" {
					var other contracts.Attempt
					if _, err := a.Store.Get(ctx, "attempt", "other-attempt", &other); err != nil || other.RunID != run.RunID || other.DeviceID != "other-device" {
						t.Fatal(other, err)
					}
				}
			} else {
				var rejected *Error
				if !errors.As(err, &rejected) || rejected.Code != "INPUT_POLICY_CHANGED" || input.Settlement != "not_sent" || len(p.commands) != 0 {
					t.Fatal("grant change reached native effect", input, err, len(p.commands))
				}
			}
		})
	}
}

func TestInputAdmissionPlanningRefreshIsBoundedAndNeverRefreshesCancel(t *testing.T) {
	a, _, h, _ := inputScopeFixture(t, nil, nil, inputScopePrimary, true)
	ctx := context.Background()
	scope, err := a.inputPolicy(ctx, "w", "", h)
	if err != nil {
		t.Fatal(err)
	}
	var run contracts.Run
	a.Store.Get(ctx, "run", h.OwnerID, &run)
	run.AttemptIDs = []string{"other-device-attempt"}
	if err := a.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	if err := a.commitInputAdmission(ctx, &scope, h.DeviceID, []store.Doc{{Kind: "audit", ID: "before-effect", Workspace: "w", Value: map[string]any{}, CreateOnly: true}}, "test.planned", "input"); err != nil || !scope.ownerRefreshUsed {
		t.Fatal("planning did not refresh harmless update", err)
	}
	run.AttemptIDs = append(run.AttemptIDs, "another-device-attempt")
	if err := a.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	if err := a.commitInputAdmission(ctx, &scope, h.DeviceID, nil, "test.second_refresh", "input"); !errors.Is(err, store.ErrConflict) {
		t.Fatal("admission refreshed more than once", err)
	}
	newScope, err := a.inputPolicy(ctx, "w", "", h)
	if err != nil {
		t.Fatal(err)
	}
	run.CancelRequested = true
	if err := a.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	if err := a.commitInputAdmission(ctx, &newScope, h.DeviceID, nil, "test.cancelled", "input"); !errors.Is(err, store.ErrConflict) {
		t.Fatal("planning refreshed real cancellation", err)
	}
}
