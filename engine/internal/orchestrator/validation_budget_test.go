package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/workersup"
)

func authorBudgetFixture(t *testing.T) *Orchestrator {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	a := authority.New(db, ev, []providers.Provider{p})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Root: root, Apps: map[string]string{"android": "dev.vilox.fixture"}}); err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
	}
	workers := &workersup.Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
	network := netplane.New(db, ev)
	t.Cleanup(func() { network.Close() })
	o := New(db, a, authz.New(db), ev, network, workers)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := o.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	if err = os.WriteFile(filepath.Join(root, "budget.vilox.ts"), []byte(`import {test} from '@vilox/test';test.beforeEach(async()=>{});test('declared budget',{requires:{}},async()=>{});`), 0600); err != nil {
		t.Fatal(err)
	}
	return o
}

func collectBudgetProject(t *testing.T, o *Orchestrator, use map[string]any, run map[string]any) workersup.Definition {
	t.Helper()
	ws, err := o.Workspace(t.Context(), "w")
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"projects": []any{map[string]any{"name": "budget", "platform": "android", "deviceIds": []string{"fake-device"}, "use": use}}}
	if run != nil {
		config["run"] = run
	}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(ws.Root, "vilox.config.ts"), []byte("import {defineConfig} from '@vilox/test';export default defineConfig("+string(raw)+");"), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := o.Collect(t.Context(), "w", []string{"budget.vilox.ts"}, nil, "budget")
	if err != nil {
		t.Fatal("real author collection", err)
	}
	return d
}

func TestRealProjectBudgetsFreezeAndStartWithoutBusinessCeilings(t *testing.T) {
	o := authorBudgetFixture(t)
	const goMilliseconds = int((1<<63 - 1) / time.Millisecond)
	var testID string
	for _, milliseconds := range []int{400000, 2147483648, goMilliseconds} {
		t.Run(fmt.Sprint(milliseconds), func(t *testing.T) {
			d := collectBudgetProject(t, o, map[string]any{"retry": 12, "timeoutMs": milliseconds, "recovery": map[string]any{"max": 4, "baseline": "beforeEach", "timeoutMs": 400000}}, map[string]any{"timeouts": map[string]any{"test": "400000ms", "inputSettle": "400000ms", "lifecycleSettle": "400001ms", "actionability": "6m"}})
			test := d.Manifest[0]
			if testID == "" {
				testID = test.TestID
			} else if test.TestID != testID {
				t.Fatal("budget defaults changed the author testId", test.TestID, testID)
			}
			if test.Options.Retry != 12 || test.Options.TimeoutMs != milliseconds || test.Options.Recovery.Max != 4 || test.Options.Recovery.TimeoutMs != 400000 {
				t.Fatal("frozen declaration changed", test.Options)
			}
			version, err := o.Freeze(t.Context(), "w", "", d.DefinitionHash, nil, "")
			if err != nil {
				t.Fatal(err)
			}
			run, err := o.Start(t.Context(), "w", version.DefinitionHash, []string{"fake-device"}, "regression", false, nil, false)
			if err != nil {
				t.Fatal("real run.start rejected declared budgets", err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			for run.SealedAt == "" {
				wake := o.Store.Wake()
				run, err = o.Status(ctx, "w", run.RunID)
				if err != nil {
					t.Fatal(err)
				}
				if run.SealedAt != "" {
					break
				}
				select {
				case <-wake:
				case <-ctx.Done():
					t.Fatal("short author body waited for its maximum budget", ctx.Err())
				}
			}
			if len(run.AttemptIDs) != 1 {
				t.Fatal(run)
			}
			var attempt contracts.Attempt
			if _, err = o.Store.Get(ctx, "attempt", run.AttemptIDs[0], &attempt); err != nil || attempt.Lifecycle != "completed" || len(attempt.AuthorFailures) != 0 {
				t.Fatal("actual Worker failed", attempt, err)
			}
		})
	}
}

func TestRealCollectedDurationOverflowRejectsStartBeforeAnyHoldOrInput(t *testing.T) {
	const overflow = int((1<<63-1)/time.Millisecond) + 1
	for _, field := range []string{"test", "recovery", "inputSettle", "lifecycleSettle", "actionability", "project-test"} {
		t.Run(field, func(t *testing.T) {
			o := authorBudgetFixture(t)
			use := map[string]any{"retry": 12, "timeoutMs": 400000, "recovery": map[string]any{"max": 4, "baseline": "beforeEach", "timeoutMs": 400000}}
			run := map[string]any{}
			want := "INVALID_TEST_TIMEOUT"
			switch field {
			case "test":
				use["timeoutMs"] = overflow
			case "recovery":
				use["recovery"].(map[string]any)["timeoutMs"] = overflow
				want = "INVALID_CASE_RECOVERY_POLICY"
			default:
				key := field
				if field == "project-test" {
					key = "test"
				}
				run["timeouts"] = map[string]any{key: fmt.Sprint(overflow) + "ms"}
				if field == "inputSettle" {
					want = "INVALID_INPUT_SETTLEMENT_BUDGET"
				}
				if field == "lifecycleSettle" {
					want = "INVALID_LIFECYCLE_SETTLEMENT_BUDGET"
				}
				if field == "actionability" {
					want = "INVALID_ACTIONABILITY_BUDGET"
				}
			}
			d := collectBudgetProject(t, o, use, run)
			if _, err := o.Start(t.Context(), "w", d.DefinitionHash, []string{"fake-device"}, "regression", false, nil, false); err == nil || err.Error() != want {
				t.Fatal("overflow reached admission", field, err, want)
			}
			for _, kind := range []string{"hold", "input", "attempt", "run"} {
				rows, err := o.Store.List(t.Context(), kind, "w")
				if err != nil || len(rows) != 0 {
					t.Fatal("invalid budget took execution ownership", kind, len(rows), err)
				}
			}
			dv, err := o.Authority.Device(t.Context(), "fake-device")
			if err != nil || dv.HoldID != "" || dv.Fenced {
				t.Fatal("invalid budget changed the native owner", dv, err)
			}
		})
	}
}

func TestAuthorMillisecondsChecksBeforeNanosecondConversion(t *testing.T) {
	const maximum = int((1<<63 - 1) / time.Millisecond)
	for _, v := range []int{-1, 0, maximum + 1} {
		if _, err := authorBudget(v, "INVALID_TEST_TIMEOUT"); err == nil {
			t.Fatal("invalid duration converted", v)
		}
	}
	for _, v := range []int{1, 400000, 2147483648, maximum} {
		got, err := authorBudget(v, "INVALID_TEST_TIMEOUT")
		if err != nil || got/time.Millisecond != time.Duration(v) || got <= 0 {
			t.Fatal(v, got, err)
		}
	}
}
