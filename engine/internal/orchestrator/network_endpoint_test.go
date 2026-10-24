package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Only the external reverse carrier is a fixture. Session/endpoint ownership,
// native Authority input admission/settlement, closure and reclamation are real.
type managedRouteProbe struct{}

func (*managedRouteProbe) PlanProxyRoute(context.Context, contracts.Device, string, int64) (map[string]string, error) {
	return map[string]string{"fixture": "reverse"}, nil
}
func (*managedRouteProbe) OpenProxyRoute(_ context.Context, r proxyroute.Route) (string, error) {
	return proxyroute.Proof("fixture-ready", r), nil
}
func (*managedRouteProbe) CloseProxyRoute(_ context.Context, r proxyroute.Route) (string, error) {
	return proxyroute.Proof("fixture-closed", r), nil
}
func (*managedRouteProbe) ConfirmProxyRouteAbsent(_ context.Context, r proxyroute.Route) (string, error) {
	return proxyroute.Proof("fixture-absent", r), nil
}
func (*managedRouteProbe) VerifyProxyRoute(context.Context, proxyroute.Route) error { return nil }

func deliveredNetwork(t *testing.T, o *Orchestrator, r contracts.Run, h contracts.Hold, s contracts.NetworkSession) contracts.Binding {
	t.Helper()
	ctx := context.Background()
	// Native policy consumes the frozen definition even for run-finalization
	// input with no attempt. This is the same scope as a production managed run.
	r.DefinitionHash = "definition"
	if err := o.Store.Put(ctx, "run", r.RunID, "w", r); err != nil {
		t.Fatal(err)
	}
	if err := o.Store.Put(ctx, "definition", "definition", "w", map[string]any{"workspaceId": "w", "config": map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}}}}); err != nil {
		t.Fatal(err)
	}
	b, err := o.Net.ActivateRun(ctx, "w", h.DeviceID, r.RunID, s.SessionID, "managed", contracts.NetworkEndpointClient{AppID: "dev.vilox.fixture", DefinitionHash: "definition", ClientGeneration: h.Epoch}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Net.ProxyEndpoint(ctx, "w", s.SessionID, h.DeviceID, r.RunID, b.BindingID); err != nil {
		t.Fatal(err)
	}
	if err := o.Net.CloseAttempt(ctx, "w", s.SessionID, h.DeviceID, r.RunID, "managed"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []struct{ suffix, kind string }{{"worker", "worker_process"}, {"operations", "attempt_operations"}} {
		c := contracts.ResourceClosure{ResourceID: "managed:" + kind.suffix, Kind: kind.kind, OwnerScope: "attempt", OwnerID: "managed", DeviceID: h.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: "fixture-retired:" + kind.suffix}
		if err := o.Store.Put(ctx, "closure", c.ResourceID, "w", c); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

func TestManagedNetworkFinalizerTerminatesOnceAndReclaimsEndpoints(t *testing.T) {
	o, r, h, s, _ := managedNetworkFixture(t, nil)
	deliveredNetwork(t, o, r, h, s)
	if err := o.retireDeviceExecution(context.Background(), "w", h); err != nil {
		t.Fatal(err)
	}
	if err := o.retireNetworkClients(context.Background(), r, h.DeviceID, h); err != nil {
		t.Fatal(err)
	}
	inputs, err := o.Authority.Inputs(context.Background(), r.RunID)
	if err != nil || len(inputs) != 1 || inputs[0].Operation != "terminate" || inputs[0].Settlement != "settled_ok" {
		t.Fatal(inputs, err)
	}
	if err := o.retireNetworkClients(context.Background(), r, h.DeviceID, h); err != nil {
		t.Fatal(err)
	}
	after, _ := o.Authority.Inputs(context.Background(), r.RunID)
	if len(after) != 1 {
		t.Fatal("finalization retried native termination")
	}
	endpoints, _ := o.Net.RunEndpoints(context.Background(), "w", r.RunID, h.DeviceID)
	for _, e := range endpoints {
		if e.RetirementStatus != "reclaimable" || e.Delivered && e.RetirementInputID != inputs[0].InputID {
			t.Fatal(e)
		}
	}
}

func TestManagedNetworkUnexposedAndUIOnlyDoNotTerminateApp(t *testing.T) {
	o, r, h, _, _ := managedNetworkFixture(t, nil)
	if err := o.retireNetworkClients(context.Background(), r, h.DeviceID, h); err != nil {
		t.Fatal(err)
	}
	inputs, err := o.Authority.Inputs(context.Background(), r.RunID)
	if err != nil || len(inputs) != 0 {
		t.Fatal("unexposed endpoint terminated App", inputs, err)
	}
	if err := o.retireNetworkClients(context.Background(), contracts.Run{RunID: "ui-only", WorkspaceID: "w"}, h.DeviceID, h); err != nil {
		t.Fatal(err)
	}
	inputs, _ = o.Authority.Inputs(context.Background(), r.RunID)
	if len(inputs) != 0 {
		t.Fatal("UI-only run terminated App")
	}
}

func TestManagedNetworkCancelledFinalizerTerminatesFrozenApp(t *testing.T) {
	for _, cancel := range []string{"run", "device"} {
		t.Run(cancel, func(t *testing.T) {
			o, r, h, s, _ := managedNetworkFixture(t, nil)
			deliveredNetwork(t, o, r, h, s)
			ctx := context.Background()
			var err error
			if cancel == "run" {
				r, err = o.Cancel(ctx, "w", r.RunID)
			} else {
				r, err = o.CancelDevice(ctx, "w", r.RunID, h.DeviceID)
			}
			if err != nil {
				t.Fatal(err)
			}
			device, err := o.Authority.Device(ctx, h.DeviceID)
			if err != nil || device.Fenced || device.Epoch != h.Epoch {
				t.Fatal("idle managed cancellation advanced native generation", device, err)
			}
			if err := o.retireDeviceExecution(ctx, "w", h); err != nil {
				t.Fatal(err)
			}
			if err := o.retireNetworkClients(ctx, r, h.DeviceID, h); err != nil {
				t.Fatal(err)
			}
			inputs, err := o.Authority.Inputs(ctx, r.RunID)
			if err != nil || len(inputs) != 1 || inputs[0].Operation != "terminate" || inputs[0].Settlement != "settled_ok" {
				t.Fatal(inputs, err)
			}
		})
	}
}

func TestManagedNetworkCancellationStillStopsUnknownInput(t *testing.T) {
	o, r, h, s, provider := managedNetworkFixture(t, nil)
	deliveredNetwork(t, o, r, h, s)
	ctx := context.Background()
	if err := provider.SetInputFault("unknown", "disconnect"); err != nil {
		t.Fatal(err)
	}
	input, err := o.Authority.Input(ctx, "w", h.HoldID, "", "unknown", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	if err == nil || input.Settlement != "unknown_maybe_dispatched" {
		t.Fatal(input, err)
	}
	r, err = o.Cancel(ctx, "w", r.RunID)
	if err != nil {
		t.Fatal(err)
	}
	device, err := o.Authority.Device(ctx, h.DeviceID)
	if err != nil || !device.Fenced || device.Epoch == h.Epoch {
		t.Fatal("unknown input bypassed native stop", device, err)
	}
	if err := o.retireNetworkClients(ctx, r, h.DeviceID, h); err == nil {
		t.Fatal("cross-epoch termination or reservation reclamation admitted")
	}
	inputs, err := o.Authority.Inputs(ctx, r.RunID)
	if err != nil || len(inputs) != 1 || inputs[0].InputID != "unknown" {
		t.Fatal("unknown input was replayed or followed by terminate", inputs, err)
	}
}

func TestManagedNetworkReconciliationRetiresOriginalFencedClientAndRestoresSession(t *testing.T) {
	o, r, h, s, _ := managedNetworkFixture(t, func(base *testdevice.Provider) providers.Provider {
		return &completionProvider{Provider: base}
	})
	ctx := context.Background()
	deliveredNetwork(t, o, r, h, s)
	r, err := o.Status(ctx, "w", r.RunID)
	if err != nil {
		t.Fatal(err)
	}
	input, err := o.Authority.Input(ctx, "w", h.HoldID, "", "completed-before-cancel", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	if err != nil || input.Settlement != "settled_ok" {
		t.Fatal(input, err)
	}
	d, err := o.Authority.Device(ctx, h.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	d.PreparationID = "prepare-completion"
	p := contracts.PreparationRecord{PreparationID: d.PreparationID, WorkspaceID: "w", DeviceID: d.DeviceID, Kind: "native", State: "completed", BaseDevice: d, CandidateDevice: d, BindingProof: map[string]any{"fixture": true}}
	if err := o.Store.Batch(ctx, []store.Doc{{Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "preparation", ID: p.PreparationID, Workspace: "w", Value: p}}, "test.prepared", d.DeviceID, nil); err != nil {
		t.Fatal(err)
	}
	if err := o.retireDeviceExecution(ctx, "w", h); err != nil {
		t.Fatal(err)
	}
	if d, err = o.Authority.Stop(ctx, "w", d); err != nil {
		t.Fatal(err)
	}
	// An earlier finalizer reserved this identity but the ordinary input gate
	// rejected it before creating a native ledger entry. Recovery uses that id.
	if _, err := o.Net.ClaimRetirementInput(ctx, "w", r.RunID, h.DeviceID, "pinned-retirement"); err != nil {
		t.Fatal(err)
	}
	if err := o.Net.MarkClientRetirementUnresolved(ctx, "w", r.RunID, h.DeviceID); err != nil {
		t.Fatal(err)
	}
	r.Lifecycle, r.SealedAt = "sealed", store.Now()
	if err := o.Store.Put(ctx, "run", r.RunID, "w", r); err != nil {
		t.Fatal(err)
	}
	if err := o.ReconcileRunDevice(ctx, "w", d, h); err != nil {
		t.Fatal(err)
	}
	completionReleased(t, o, h, nil)
	var session contracts.NetworkSession
	if _, err := o.Store.Get(ctx, "network_session", s.SessionID, &session); err != nil || session.BorrowedBy != "" || session.State != "active" {
		t.Fatal(session, err)
	}
	inputs, err := o.Authority.Inputs(ctx, r.RunID)
	if err != nil || len(inputs) != 2 {
		t.Fatal(inputs, err)
	}
	var retired contracts.NativeInput
	if _, err := o.Store.Get(ctx, "input", "pinned-retirement", &retired); err != nil || retired.Settlement != "settled_ok" || retired.Epoch == h.Epoch {
		t.Fatal(retired, err)
	}
	var original contracts.NativeInput
	if _, err := o.Store.Get(ctx, "input", input.InputID, &original); err != nil || !reflect.DeepEqual(original, input) {
		t.Fatal("original input history changed", original, err)
	}
	after, err := o.Status(ctx, "w", r.RunID)
	if err != nil || !reflect.DeepEqual(r, after) {
		t.Fatal("sealed run rewritten", after, err)
	}
	completionGatesEmpty(t, o)
}

func TestManagedNetworkUncertainOpStopsBeforeAnyCancellation(t *testing.T) {
	o, r, h, s, provider := managedNetworkFixture(t, nil)
	ctx := context.Background()
	r.DefinitionHash = "definition"
	if err := o.Store.Put(ctx, "run", r.RunID, "w", r); err != nil {
		t.Fatal(err)
	}
	if err := o.Store.Put(ctx, "definition", r.DefinitionHash, "w", map[string]any{"workspaceId": "w", "config": map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}}}}); err != nil {
		t.Fatal(err)
	}
	b, err := o.Net.ActivateRun(ctx, "w", h.DeviceID, r.RunID, s.SessionID, "uncertain-op", contracts.NetworkEndpointClient{AppID: "dev.vilox.fixture", DefinitionHash: r.DefinitionHash, ClientGeneration: h.Epoch}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	a := contracts.Attempt{AttemptID: "uncertain-op", RunID: r.RunID, DefinitionHash: r.DefinitionHash, DeviceID: h.DeviceID, HoldID: h.HoldID, EpochAtStart: h.Epoch, BindingID: b.BindingID, Lifecycle: "running"}
	if err := o.Store.Put(ctx, "attempt", a.AttemptID, "w", a); err != nil {
		t.Fatal(err)
	}
	principal := authz.Principal{Kind: "worker", AttemptID: a.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
	if _, err := o.Op(ctx, principal, "w", a.AttemptID, "net.proxy", nil); err != nil {
		t.Fatal(err)
	}
	if err := provider.SetInputFault("op-unknown", "disconnect"); err != nil {
		t.Fatal(err)
	}
	_, err = o.Op(ctx, principal, "w", a.AttemptID, "launch", map[string]any{"inputId": "op-unknown"})
	var uncertain *authority.Error
	if !errors.As(err, &uncertain) || uncertain.Code != "INPUT_UNCERTAIN" {
		t.Fatal(err)
	}
	device, err := o.Authority.Device(ctx, h.DeviceID)
	if err != nil || !device.Fenced || device.Epoch == h.Epoch {
		t.Fatal("uncertain Op failed to stop/fence its managed owner", device, err)
	}
	current, err := o.Status(ctx, "w", r.RunID)
	if err != nil || current.CancelRequested {
		t.Fatal("test depended on manual cancellation", current, err)
	}
}

type heldNetworkTermination struct {
	providers.Provider
	entered, release chan struct{}
	calls            atomic.Int32
}

func (p *heldNetworkTermination) Input(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	if c.Operation != "terminate" {
		return p.Provider.Input(ctx, d, c)
	}
	p.calls.Add(1)
	close(p.entered)
	select {
	case <-p.release:
		return contracts.Receipt{}, errors.New("fixture unavailable after held dispatch")
	case <-ctx.Done():
		return contracts.Receipt{}, ctx.Err()
	}
}

func TestManagedNetworkHeldTerminationNeverReclaimsOrRetriesUnknownInput(t *testing.T) {
	var p *heldNetworkTermination
	o, r, h, s, _ := managedNetworkFixture(t, func(base *testdevice.Provider) providers.Provider {
		p = &heldNetworkTermination{Provider: base, entered: make(chan struct{}), release: make(chan struct{})}
		return p
	})
	deliveredNetwork(t, o, r, h, s)
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(p.release) }) })
	if err := o.retireDeviceExecution(context.Background(), "w", h); err != nil {
		t.Fatal(err)
	}
	o.Authority.SetSettleTimeoutForTest(50 * time.Millisecond)
	done := make(chan error, 1)
	go func() { done <- o.retireNetworkClients(context.Background(), r, h.DeviceID, h) }()
	select {
	case <-p.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("termination was not dispatched")
	}
	if _, err := o.Cancel(context.Background(), "w", r.RunID); err != nil {
		t.Fatal(err)
	}
	device, err := o.Authority.Device(context.Background(), h.DeviceID)
	if err != nil || !device.Fenced || device.Epoch == h.Epoch {
		t.Fatal("active native input did not take the immediate cancel fence", device, err)
	}
	endpoints, _ := o.Net.RunEndpoints(context.Background(), "w", r.RunID, h.DeviceID)
	for _, e := range endpoints {
		if e.Delivered && (e.RetirementStatus == "reclaimable" || e.RetirementInputID == "") {
			t.Fatal("held input lost reservation", e)
		}
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("unknown input accepted")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("unknown input did not return fenced")
	}
	if err := o.retireNetworkClients(context.Background(), r, h.DeviceID, h); err == nil {
		t.Fatal("unknown termination retried or reclaimed")
	}
	if p.calls.Load() != 1 {
		t.Fatal("termination dispatched twice")
	}
	inputs, _ := o.Authority.Inputs(context.Background(), r.RunID)
	if len(inputs) != 1 || inputs[0].Settlement != "unknown_maybe_dispatched" && inputs[0].Settlement != "unknown_in_flight" {
		t.Fatal(inputs)
	}
	release.Do(func() { close(p.release) })
}
