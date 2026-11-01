package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"testing"
	"time"
)

func TestInputBudgetDefaultsSeparateManualAndQualificationLifecycle(t *testing.T) {
	a := New(nil, nil, nil)
	for _, kind := range []string{"manual", "studio"} {
		for _, operation := range []string{"install", "reset", "tap", "type", "swipe", "gesture", "key", "launch", "terminate"} {
			t.Run(kind+"/"+operation, func(t *testing.T) {
				want := 20 * time.Second
				if operation == "install" || operation == "reset" {
					want = 3 * time.Minute
				}
				got, err := a.inputBudget(context.Background(), contracts.Hold{OwnerKind: kind}, "", operation)
				if err != nil || got != want {
					t.Fatal("operation default budget mismatch", got, want, err)
				}
			})
		}
	}
}

func budgetDefinition(t *testing.T, a *Authority, values map[string]any) (contracts.Hold, string) {
	t.Helper()
	ctx := context.Background()
	run := contracts.Run{RunID: "budget-run", WorkspaceID: "w", DefinitionHash: "budget-definition", Kind: "regression"}
	if err := a.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	attempt := contracts.Attempt{AttemptID: "budget-attempt", RunID: run.RunID, DefinitionHash: run.DefinitionHash}
	if err := a.Store.Put(ctx, "attempt", attempt.AttemptID, "w", attempt); err != nil {
		t.Fatal(err)
	}
	definition := map[string]any{"workspaceId": "w", "config": map[string]any{"run": map[string]any{"timeouts": values}}}
	if err := a.Store.Put(ctx, "definition", run.DefinitionHash, "w", definition); err != nil {
		t.Fatal(err)
	}
	return contracts.Hold{OwnerKind: "run", OwnerID: run.RunID}, attempt.AttemptID
}

func TestFrozenInputAndLifecycleBudgetsAreIndependentAndTakePrecedence(t *testing.T) {
	a, _, _ := setup(t)
	a.SetSettleTimeoutForTest(25 * time.Millisecond)
	h, attempt := budgetDefinition(t, a, map[string]any{"inputSettle": "17s", "lifecycleSettle": "150s"})
	for _, attemptID := range []string{"", attempt} {
		for _, operation := range []string{"install", "reset", "tap", "launch"} {
			want := 17 * time.Second
			if operation == "install" || operation == "reset" {
				want = 150 * time.Second
			}
			got, err := a.inputBudget(context.Background(), h, attemptID, operation)
			if err != nil || got != want {
				t.Fatal("frozen operation budget lost precedence", attemptID, operation, got, want, err)
			}
		}
	}
}

func TestFrozenBudgetMissingKeyUsesItsOwnCurrentDefault(t *testing.T) {
	a, _, _ := setup(t)
	h, attempt := budgetDefinition(t, a, map[string]any{"inputSettle": "7s"})
	for _, attemptID := range []string{"", attempt} {
		got, err := a.inputBudget(context.Background(), h, attemptID, "install")
		if err != nil || got != 3*time.Minute {
			t.Fatal("ordinary input timeout leaked into lifecycle budget", got, err)
		}
	}
	h, attempt = budgetDefinition(t, a, map[string]any{"lifecycleSettle": "4m"})
	for _, attemptID := range []string{"", attempt} {
		got, err := a.inputBudget(context.Background(), h, attemptID, "tap")
		if err != nil || got != 20*time.Second {
			t.Fatal("lifecycle timeout leaked into ordinary input budget", got, err)
		}
	}
}

func TestFrozenBudgetsRejectInvalidValuesAndOnlyLimitDurationRepresentation(t *testing.T) {
	a, _, _ := setup(t)
	for _, category := range []struct{ key, operation, invalidCode string }{
		{"inputSettle", "tap", "INVALID_INPUT_SETTLEMENT_BUDGET"},
		{"lifecycleSettle", "install", "INVALID_LIFECYCLE_SETTLEMENT_BUDGET"},
	} {
		for _, invalid := range []any{"", "not-a-duration", "0s", "-1s", "9223372036854775808ns", 123, true, nil, []string{"20s"}} {
			h, attempt := budgetDefinition(t, a, map[string]any{category.key: invalid})
			for _, attemptID := range []string{"", attempt} {
				got, err := a.inputBudget(context.Background(), h, attemptID, category.operation)
				if err == nil || err.Error() != category.invalidCode || got != 0 {
					t.Fatal("invalid frozen budget admitted", category.key, invalid, got, err)
				}
			}
		}
		for _, value := range []string{"5m1ns", "400000ms", "9223372036854775807ns"} {
			h, attempt := budgetDefinition(t, a, map[string]any{category.key: value})
			want, _ := time.ParseDuration(value)
			for _, attemptID := range []string{"", attempt} {
				got, err := a.inputBudget(context.Background(), h, attemptID, category.operation)
				if err != nil || got != want {
					t.Fatal("representable declared budget rejected", category.key, got, want, err)
				}
			}
		}
	}
}

func TestSettleTimeoutTestOverrideCoversBothDefaultCategories(t *testing.T) {
	a := New(nil, nil, nil)
	a.SetSettleTimeoutForTest(25 * time.Millisecond)
	for _, kind := range []string{"manual", "studio"} {
		for _, operation := range []string{"install", "reset", "tap", "launch"} {
			got, err := a.inputBudget(context.Background(), contracts.Hold{OwnerKind: kind}, "", operation)
			if err != nil || got != 25*time.Millisecond {
				t.Fatal("fault-test override did not cover operation category", kind, operation, got, err)
			}
		}
	}
}

type deadlineBudgetProvider struct {
	providers.Provider
	remaining time.Duration
}

func (p *deadlineBudgetProvider) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	if deadline, ok := ctx.Deadline(); ok {
		p.remaining = time.Until(deadline)
	}
	return p.Provider.Execute(ctx, d, command)
}

func (p *deadlineBudgetProvider) ExecuteTool(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.Receipt, error) {
	if deadline, ok := ctx.Deadline(); ok {
		p.remaining = time.Until(deadline)
	}
	return p.Provider.(providers.ToolExecutor).ExecuteTool(ctx, d, command)
}

func TestInputDispatchUsesTheSelectedOperationBudget(t *testing.T) {
	for _, operation := range []string{"launch", "install", "reset"} {
		t.Run(operation, func(t *testing.T) {
			a, p, hold := setup(t)
			observed := &deadlineBudgetProvider{Provider: p}
			a.providers["android"] = observed
			params := map[string]any{"app": "dev.vilox.fixture"}
			want := 20 * time.Second
			if operation == "install" {
				params["artifact"] = "isolated-fixture.apk"
				want = 3 * time.Minute
			}
			if operation == "reset" {
				params["mode"] = "app-data"
				want = 3 * time.Minute
			}
			input, err := a.Input(context.Background(), "w", hold.HoldID, "", "budget-input", operation, params, "")
			if err != nil || input.Settlement != "settled_ok" {
				t.Fatal(input, err)
			}
			if observed.remaining <= 0 || observed.remaining > want || observed.remaining < want-time.Second {
				t.Fatal("provider got a different deadline budget", observed.remaining, want)
			}
		})
	}
}

func TestFrozenLongBudgetsReachActualProviderWithoutAWaitingCeiling(t *testing.T) {
	for _, operation := range []string{"launch", "reset"} {
		t.Run(operation, func(t *testing.T) {
			a, p, hold := setup(t)
			hold = frozenActRun(t, a, hold, nil, nil)
			var definition map[string]any
			if _, err := a.Store.Get(t.Context(), "definition", "act-definition", &definition); err != nil {
				t.Fatal(err)
			}
			definition["config"].(map[string]any)["run"] = map[string]any{"timeouts": map[string]any{"inputSettle": "400000ms", "lifecycleSettle": "400001ms"}}
			if err := a.Store.Put(t.Context(), "definition", "act-definition", "w", definition); err != nil {
				t.Fatal(err)
			}
			observed := &deadlineBudgetProvider{Provider: p}
			a.providers["android"] = observed
			params := map[string]any{"app": "dev.vilox.fixture"}
			want := 400000 * time.Millisecond
			if operation == "reset" {
				params["mode"] = "app-data"
				want = 400001 * time.Millisecond
			}
			input, err := a.Input(t.Context(), "w", hold.HoldID, "act-attempt", "declared-long-budget", operation, params, "")
			if err != nil || input.Settlement != "settled_ok" {
				t.Fatal(input, err)
			}
			if observed.remaining > want || observed.remaining < want-time.Second {
				t.Fatal("declared long budget was replaced", observed.remaining, want)
			}
		})
	}
}
