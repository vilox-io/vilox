package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func assertNoVerificationRunDispatch(t *testing.T, o *Orchestrator) {
	t.Helper()
	for _, kind := range []string{"run", "run_plan", "run_native_scope", "hold", "attempt", "input", "network_session"} {
		rows, err := o.Store.List(context.Background(), kind, "")
		if err != nil || len(rows) != 0 {
			t.Fatalf("failed admission retained %s: %d, %v", kind, len(rows), err)
		}
	}
	var queued int
	if err := o.Store.DB.QueryRow("SELECT count(*) FROM events WHERE kind='run.queued'").Scan(&queued); err != nil || queued != 0 {
		t.Fatal("failed admission announced a run", queued, err)
	}
	o.runMu.Lock()
	defer o.runMu.Unlock()
	if len(o.active) != 0 {
		t.Fatal("failed admission dispatched execution", len(o.active))
	}
}

func TestFrozenVerificationRejectsDraftContextAndAmbiguousSelectors(t *testing.T) {
	ctx := context.Background()
	o, caseID := verificationFixture(t)
	version, err := o.Freeze(ctx, "w", caseID, "", draftRevision(t, o, "w", caseID))
	if err != nil {
		t.Fatal(err)
	}
	for _, execute := range []bool{false, true} {
		for _, byCase := range []bool{false, true} {
			for _, field := range []string{"goal", "expected", "budget", "userPath", "mock", "sourceRefs", "knowledgeRoots", "selectors"} {
				name := field + map[bool]string{false: "-plan", true: "-execute"}[execute] + map[bool]string{false: "-definition", true: "-case"}[byCase]
				t.Run(name, func(t *testing.T) {
					selectedCase, selectedDefinition := "", version.DefinitionHash
					if byCase {
						selectedCase, selectedDefinition = caseID, ""
					}
					var goal, path string
					var expected, budget, mock map[string]any
					var refs, roots []string
					want := "FROZEN_VERIFICATION_CONTEXT_NOT_ALLOWED"
					switch field {
					case "goal":
						goal = "a changed requirement"
					case "expected":
						expected = map[string]any{"search": "new behavior"}
					case "budget":
						budget = map[string]any{"maxSteps": 1}
					case "userPath":
						path = "Open the new Search tab"
					case "mock":
						mock = proposedScopes()
					case "sourceRefs":
						refs = []string{"new-search.ts"}
					case "knowledgeRoots":
						roots = []string{".knowledge"}
					case "selectors":
						selectedCase, selectedDefinition = caseID, version.DefinitionHash
						want = "VERIFICATION_FROZEN_SELECTOR_AMBIGUOUS"
					}
					result, submitErr := o.SubmitVerification(ctx, "w", goal, expected, selectedCase, selectedDefinition, []string{"android"}, budget, path, mock, refs, roots, execute, false, false, nil, nil)
					if result != nil || submitErr == nil || submitErr.Error() != want {
						t.Fatal("conflicting frozen request was accepted", result, submitErr)
					}
				})
			}
		}
	}
	assertNoVerificationRunDispatch(t, o)
	rows, err := o.Store.List(ctx, "verification_request", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal("rejected context created a verification task", len(rows), err)
	}
}

func TestVerificationRunAssociationCommitsBeforeDispatchAndSurvivesReopen(t *testing.T) {
	for _, mode := range []string{"case", "definition", "draft"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			o, caseID := verificationFixture(t)
			// This real SQLite assertion runs in the admission transaction. It
			// rejects the former ordering, where run.queued committed first.
			_, err := o.Store.DB.Exec(`CREATE TRIGGER require_verification_before_queue BEFORE INSERT ON events
WHEN NEW.kind='run.queued' BEGIN
 SELECT CASE WHEN (SELECT count(*) FROM docs v JOIN docs r ON r.kind='run' AND r.id=NEW.subject
  WHERE v.kind='verification_request' AND v.workspace=NEW.workspace
   AND json_extract(v.body,'$.runId')=r.id
   AND json_extract(v.body,'$.definitionHash')=json_extract(r.body,'$.definitionHash')
   AND json_extract(v.body,'$.state')='running') != 1
 THEN RAISE(ABORT,'verification must commit with run') END; END`)
			if err != nil {
				t.Fatal(err)
			}
			var result map[string]any
			if mode == "draft" {
				gateway, _ := localMockPlanner(t, o, plannerOutput(generatedUIFlow, nil))
				result, err = o.SubmitVerification(ctx, "w", "Generate and verify Search", nil, "", "", []string{"android"}, nil, "", nil, nil, nil, true, false, false, nil, gateway)
			} else {
				version, freezeErr := o.Freeze(ctx, "w", caseID, "", draftRevision(t, o, "w", caseID))
				if freezeErr != nil {
					t.Fatal(freezeErr)
				}
				selectedCase, selectedDefinition := caseID, ""
				if mode == "definition" {
					selectedCase, selectedDefinition = "", version.DefinitionHash
				}
				result, err = o.SubmitVerification(ctx, "w", "", nil, selectedCase, selectedDefinition, []string{"android"}, nil, "", nil, nil, nil, true, false, false, nil, nil)
			}
			if err != nil || result["state"] != "running" {
				t.Fatal(result, err)
			}
			run := waitVerificationRun(t, o, result["run"].(contracts.Run).RunID)
			verificationID := result["verificationId"].(string)
			var request map[string]any
			if _, err = o.Store.Get(ctx, "verification_request", verificationID, &request); err != nil || request["runId"] != run.RunID || request["definitionHash"] != run.DefinitionHash || request["state"] != "running" {
				t.Fatal("durable association differs from the admitted run", request, err)
			}
			// No previously admitted request can acquire a second run, even if
			// an internal caller reads the latest request instead of a stale copy.
			_, err = o.startRun(ctx, "w", run.DefinitionHash, []string{"android"}, run.Kind, false, false, &runAdmission{request: request})
			if err == nil || err.Error() != "VERIFICATION_RUN_ALREADY_ADMITTED" {
				t.Fatal("one verification acquired a second run", err)
			}
			rows, err := o.Store.List(ctx, "run", "w")
			if err != nil || len(rows) != 1 {
				t.Fatal("duplicate admission persisted another run", len(rows), err)
			}
			root, priv := o.Store.Root, o.Privacy
			if err = o.Store.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := store.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			ev, err := evidence.New(reopened, priv)
			if err != nil {
				t.Fatal(err)
			}
			reader := New(reopened, authority.New(reopened, ev, priv, nil), nil, ev, nil, nil, priv)
			status, err := reader.VerificationStatus(ctx, "w", verificationID)
			if err != nil || status["runId"] != run.RunID || status["definitionHash"] != run.DefinitionHash || status["state"] != run.Lifecycle {
				t.Fatal("reopen lost the verification/run association", status, err)
			}
			report, err := reader.VerificationReport(ctx, "w", verificationID)
			if err != nil || report["reportAvailable"] != true {
				t.Fatal("reopened verification cannot locate its sealed report", report, err)
			}
		})
	}
}

func TestVerificationAdmissionFailureRollsBackEveryRunFactAndNeverDispatches(t *testing.T) {
	for _, stage := range []string{"link", "queue-event"} {
		for _, draft := range []bool{false, true} {
			t.Run(stage+map[bool]string{false: "-frozen", true: "-draft"}[draft], func(t *testing.T) {
				ctx := context.Background()
				o, caseID := verificationFixture(t)
				trigger := `CREATE TRIGGER fail_admission BEFORE UPDATE ON docs WHEN NEW.kind='verification_request' AND json_extract(NEW.body,'$.runId') IS NOT NULL BEGIN SELECT RAISE(ABORT,'injected link write failure'); END`
				if stage == "queue-event" {
					trigger = `CREATE TRIGGER fail_admission BEFORE INSERT ON events WHEN NEW.kind='run.queued' BEGIN SELECT RAISE(ABORT,'injected admission event failure'); END`
				}
				if _, err := o.Store.DB.Exec(trigger); err != nil {
					t.Fatal(err)
				}
				var result map[string]any
				var err error
				if draft {
					gateway, _ := localMockPlanner(t, o, plannerOutput(generatedUIFlow, nil))
					result, err = o.SubmitVerification(ctx, "w", "Generate and verify", nil, "", "", []string{"android"}, nil, "", nil, nil, nil, true, false, false, nil, gateway)
				} else {
					if _, freezeErr := o.Freeze(ctx, "w", caseID, "", draftRevision(t, o, "w", caseID)); freezeErr != nil {
						t.Fatal(freezeErr)
					}
					result, err = o.SubmitVerification(ctx, "w", "", nil, caseID, "", []string{"android"}, nil, "", nil, nil, nil, true, false, false, nil, nil)
				}
				var failure *VerificationError
				if result != nil || !errors.As(err, &failure) || failure.State != "failed" || !strings.Contains(err.Error(), "injected") {
					t.Fatal("admission failure was reported as a run", result, err)
				}
				assertNoVerificationRunDispatch(t, o)
				var request map[string]any
				if _, err = o.Store.Get(ctx, "verification_request", failure.VerificationID, &request); err != nil || request["runId"] != nil || request["state"] != "failed" {
					t.Fatal("failed request retained a fictitious run", request, err)
				}
			})
		}
	}
}

func TestVerificationAdmissionRejectsChangedDraftAndTransactionalRevisionRaces(t *testing.T) {
	for _, mutation := range []string{"before-collection", "during-admission", "request-during-admission"} {
		t.Run(mutation, func(t *testing.T) {
			ctx := context.Background()
			o, caseID := verificationFixture(t)
			var draft map[string]any
			if _, err := o.Store.Get(ctx, "case_draft", caseID, &draft); err != nil {
				t.Fatal(err)
			}
			request := map[string]any{"verificationId": store.ID("verification"), "workspaceId": "w", "deviceIds": []string{"android"}, "execute": true, "state": "draft", "draft": draft}
			if err := o.Store.Put(ctx, "verification_request", getString(request, "verificationId"), "w", request); err != nil {
				t.Fatal(err)
			}
			if mutation == "before-collection" {
				if _, err := o.SaveDraft(ctx, "w", caseID, "changed after planning", "case: replacement\nsteps: []\n", "flow", nil, nil, draftRevision(t, o, "w", caseID)); err != nil {
					t.Fatal(err)
				}
			}
			collected, err := o.collectDraftDefinition(ctx, "w", caseID, *draftRevision(t, o, "w", caseID))
			if err != nil {
				t.Fatal(err)
			}
			if mutation != "before-collection" {
				kind := "case_draft"
				if mutation == "request-during-admission" {
					kind = "verification_request"
				}
				// The update occurs after admission's reads but before its CAS
				// guards in the same transaction, without a timing-dependent sleep.
				if _, err = o.Store.DB.Exec(`CREATE TRIGGER revise_during_admission AFTER INSERT ON docs WHEN NEW.kind='run' BEGIN UPDATE docs SET revision=revision+1 WHERE kind='` + kind + `'; END`); err != nil {
					t.Fatal(err)
				}
			}
			_, err = o.startRun(ctx, "w", collected.definition.DefinitionHash, []string{"android"}, "draft", false, false, &runAdmission{request: request, draft: &collected})
			if mutation == "before-collection" {
				if err == nil || err.Error() != "VERIFICATION_DRAFT_SNAPSHOT_CHANGED" {
					t.Fatal("verification silently executed an edited draft", err)
				}
			} else if !errors.Is(err, store.ErrConflict) {
				t.Fatal("transaction did not guard the collected draft/request revision", err)
			}
			assertNoVerificationRunDispatch(t, o)
			var stored map[string]any
			if _, err = o.Store.Get(ctx, "verification_request", getString(request, "verificationId"), &stored); err != nil {
				t.Fatal(err)
			}
			left, _ := json.Marshal(request)
			right, _ := json.Marshal(stored)
			if string(left) != string(right) {
				t.Fatal("failed admission changed the original verification", stored)
			}
		})
	}
}
