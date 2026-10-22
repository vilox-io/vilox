package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"testing"
)

func selectorResolverFixture(t *testing.T) (*Orchestrator, contracts.Attempt, contracts.Observation) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	priv := privacy.New(privacy.NewMemoryKeys())
	ev, err := evidence.New(s, priv)
	if err != nil {
		t.Fatal(err)
	}
	a := authority.New(s, ev, priv, []providers.Provider{p})
	if err = s.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	hold, err := a.Acquire(ctx, "w", "fake-device", "owner", "manual")
	if err != nil {
		t.Fatal(err)
	}
	observation, err := a.Observe(ctx, "w", hold.HoldID)
	if err != nil {
		t.Fatal(err)
	}
	return &Orchestrator{Store: s, Authority: a}, contracts.Attempt{AttemptID: "attempt", DeviceID: hold.DeviceID, HoldID: hold.HoldID}, observation
}

func TestResolveSelectorsReturnsOnlyTheBoundCaptureWithoutInput(t *testing.T) {
	o, attempt, observation := selectorResolverFixture(t)
	params := map[string]any{"observationId": observation.ObsID, "queries": []any{
		map[string]any{"queryId": "exact", "selector": map[string]any{"nodeId": "login", "text": map[string]any{"mode": "regex", "pattern": "^登录$"}}},
		map[string]any{"queryId": "unknown", "selector": map[string]any{"role": "button"}},
	}}
	result, err := o.resolveSelectors(context.Background(), "w", attempt, params)
	if err != nil || result.ObservationID != observation.ObsID || len(result.Results) != 2 {
		t.Fatal(result, err)
	}
	if !result.Results[0].Complete || len(result.Results[0].NodeIDs) != 1 || result.Results[0].NodeIDs[0] != "login" || len(result.Results[0].UnavailableReasons) != 0 {
		t.Fatal(result.Results[0])
	}
	if result.Results[1].Complete || len(result.Results[1].NodeIDs) != 0 || len(result.Results[1].UnavailableReasons) == 0 {
		t.Fatal("unknown was reported as absence", result.Results[1])
	}
	if inputs, err := o.Authority.Inputs(context.Background(), "owner"); err != nil || len(inputs) != 0 {
		t.Fatal("read query admitted input", inputs, err)
	}
}

func TestResolveSelectorsRejectsCrossScopeAndStaleCaptures(t *testing.T) {
	for _, condition := range []string{"workspace", "device", "provider", "input-state", "cancelled"} {
		t.Run(condition, func(t *testing.T) {
			o, attempt, observation := selectorResolverFixture(t)
			ctx := context.Background()
			workspace := "w"
			switch condition {
			case "workspace":
				workspace = "other"
			case "device":
				attempt.DeviceID = "other"
			case "provider":
				observation.ProviderInstance = "other"
				if err := o.Store.Put(ctx, "observation", observation.ObsID, "w", observation); err != nil {
					t.Fatal(err)
				}
			case "input-state":
				if _, err := o.Authority.Input(ctx, "w", attempt.HoldID, "", "changed-state", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); err != nil {
					t.Fatal(err)
				}
			case "cancelled":
				cancelled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelled
			}
			result, err := o.resolveSelectors(ctx, workspace, attempt, map[string]any{"observationId": observation.ObsID, "queries": []any{map[string]any{"queryId": "one", "selector": map[string]any{"id": "login"}}}})
			if err == nil || len(result.Results) != 0 {
				t.Fatal("invalid read scope was accepted", result, err)
			}
		})
	}
}

func TestResolveSelectorsDoesNotPublishAPartialBatch(t *testing.T) {
	o, attempt, observation := selectorResolverFixture(t)
	for _, second := range []map[string]any{
		{"queryId": "one", "selector": map[string]any{"id": "username"}},
		{"queryId": "two", "selector": map[string]any{"text": map[string]any{"mode": "regex", "pattern": "(?=x)"}}},
	} {
		result, err := o.resolveSelectors(context.Background(), "w", attempt, map[string]any{"observationId": observation.ObsID, "queries": []any{map[string]any{"queryId": "one", "selector": map[string]any{"id": "login"}}, second}})
		if err == nil || len(result.Results) != 0 || result.ObservationID != "" {
			t.Fatal("failed batch leaked a partial result", result, err)
		}
	}
}
