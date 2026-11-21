package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

func lifecycleDefinition(value any) workersup.Definition {
	return workersup.Definition{Config: map[string]any{"run": map[string]any{"timeouts": map[string]any{"lifecycleSettle": value}}}}
}

func TestAttemptNetworkLifecycleBudgetUsesExactFrozenDeclaration(t *testing.T) {
	for _, value := range []any{nil, 7, true, map[string]any{}, "", "0s", "-1s", "invalid", "9223372036854775808ns"} {
		if _, err := frozenAttemptNetworkLifecycleBudget(lifecycleDefinition(value)); err == nil || err.Error() != "INVALID_LIFECYCLE_SETTLEMENT_BUDGET" {
			t.Fatal("invalid frozen budget acquired a default", value, err)
		}
	}
	for _, config := range []map[string]any{nil, {}, {"run": nil}, {"run": map[string]any{}}, {"run": map[string]any{"timeouts": map[string]any{}}}} {
		if _, err := frozenAttemptNetworkLifecycleBudget(workersup.Definition{Config: config}); err == nil {
			t.Fatal("missing frozen budget acquired a default", config)
		}
	}
	for _, value := range []string{"7m", "400001ms", "1ms"} {
		want, _ := time.ParseDuration(value)
		if got, err := frozenAttemptNetworkLifecycleBudget(lifecycleDefinition(value)); err != nil || got != want {
			t.Fatal(value, got, want, err)
		}
	}
	parent, cancelParent := context.WithCancel(t.Context())
	defer cancelParent()
	setup, cancelSetup, err := attemptNetworkSetupContext(parent, lifecycleDefinition("7m"), contracts.Device{Platform: "android"})
	if err != nil {
		t.Fatal(err)
	}
	deadline, ok := setup.Deadline()
	if !ok || time.Until(deadline) <= 6*time.Minute || time.Until(deadline) > 7*time.Minute {
		t.Fatal("long declaration was clamped", deadline, ok)
	}
	cancelSetup()
	if parent.Err() != nil {
		t.Fatal("setup retirement cancelled the author parent", parent.Err())
	}
	setup, cancelSetup, err = attemptNetworkSetupContext(parent, lifecycleDefinition("7m"), contracts.Device{Platform: "android"})
	if err != nil {
		t.Fatal(err)
	}
	defer cancelSetup()
	cancelParent()
	if !errors.Is(setup.Err(), context.Canceled) {
		t.Fatal("setup escaped original cancellation", setup.Err())
	}
	short, cancelShort := context.WithTimeout(t.Context(), time.Minute)
	defer cancelShort()
	setup, cancelSetup, err = attemptNetworkSetupContext(short, lifecycleDefinition("7m"), contracts.Device{Platform: "android"})
	if err != nil {
		t.Fatal(err)
	}
	defer cancelSetup()
	want, _ := short.Deadline()
	if got, _ := setup.Deadline(); got != want {
		t.Fatal("setup extended caller budget", got, want)
	}
	for _, platform := range []string{"ios", "harmony"} {
		got, cancel, err := attemptNetworkSetupContext(short, workersup.Definition{}, contracts.Device{Platform: platform})
		if err != nil || got != short {
			t.Fatal("other platform read Android lifecycle budget", platform, err)
		}
		cancel()
	}
}

func TestAttemptNetworkLifecycleCollectedAuthorDeclaration(t *testing.T) {
	o := authorBudgetFixture(t)
	def := collectBudgetProject(t, o, map[string]any{}, map[string]any{"timeouts": map[string]any{"test": "3s", "lifecycleSettle": "7m"}})
	if budget, err := frozenAttemptNetworkLifecycleBudget(def); err != nil || budget != 7*time.Minute || def.Manifest[0].Options.TimeoutMs != 3000 {
		t.Fatal("actual config collection mixed lifecycle and author budgets", budget, def.Manifest[0].Options, err)
	}
	defaults := collectBudgetProject(t, o, map[string]any{}, nil)
	if budget, err := frozenAttemptNetworkLifecycleBudget(defaults); err != nil || budget != 3*time.Minute {
		t.Fatal("SDK-normalized default was not frozen", budget, err)
	}
}

func TestAttemptNetworkLifecycleNoNetworkAndOtherPlatformsDoNotReadAndroidBudget(t *testing.T) {
	o := authorBudgetFixture(t)
	def := collectBudgetProject(t, o, map[string]any{}, nil)
	delete(def.Config, "run")
	run := contracts.Run{RunID: "no-network", WorkspaceID: "w", DefinitionHash: def.DefinitionHash, DeviceIDs: []string{"fake-device"}, Lifecycle: "running", Assignments: []contracts.RunCellAssignment{{CellID: "no-network-cell", DeviceID: "fake-device", State: "pending", AttemptIDs: []string{}}}}
	if err := o.Store.Put(t.Context(), "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	hold, err := o.Authority.Acquire(t.Context(), "w", "fake-device", run.RunID, "run")
	if err != nil {
		t.Fatal(err)
	}
	d, err := o.Authority.Device(t.Context(), "fake-device")
	if err != nil {
		t.Fatal(err)
	}
	assignment := runCellForTest(t, run, d.DeviceID)
	manifest := def.Manifest[0]
	manifest.Options.TimeoutMs = 0 // Stop at unchanged author budget admission.
	a := runAttemptForTest(t, o, t.Context(), run, def, manifest, d, hold, attemptNetwork{}, 0, "", "", assignment)
	if a.Lifecycle != "definition_mismatch" || len(a.EvidenceRefs) != 0 || a.BindingID != "" {
		t.Fatal("network-free attempt read the absent Android budget", a)
	}
	for _, platform := range []string{"ios", "harmony"} {
		binding := contracts.Binding{BindingID: platform + "-binding", DeviceID: platform + "-device", OwnerScope: "run", OwnerID: "nonAndroid-run", AttemptID: platform + "-attempt", SessionID: platform + "-session", EndpointID: platform + "-endpoint"}
		endpoint := contracts.NetworkAttemptEndpoint{EndpointID: binding.EndpointID, WorkspaceID: "w", DeviceID: binding.DeviceID, RunID: binding.OwnerID, AttemptID: binding.AttemptID, SessionID: binding.SessionID, BindingID: binding.BindingID, RouteID: platform + "-route"}
		route := contracts.ProxyRoute{RouteID: endpoint.RouteID, WorkspaceID: "w", DeviceID: binding.DeviceID, SessionID: binding.SessionID, EndpointID: endpoint.EndpointID, RunID: endpoint.RunID, AttemptID: endpoint.AttemptID, Platform: platform}
		if err := o.Store.Batch(t.Context(), []store.Doc{{Kind: "binding", ID: binding.BindingID, Workspace: "w", Value: binding}, {Kind: "network_endpoint", ID: endpoint.EndpointID, Workspace: "w", Value: endpoint}, {Kind: "proxy_route", ID: route.RouteID, Workspace: "w", Value: route}}, "", "", nil); err != nil {
			t.Fatal(err)
		}
		if err := o.closeAttemptNetwork(contracts.Run{RunID: binding.OwnerID, WorkspaceID: "w", NetworkSessions: map[string]string{binding.DeviceID: binding.SessionID}}, workersup.Definition{}, contracts.Attempt{AttemptID: binding.AttemptID, DeviceID: binding.DeviceID, BindingID: binding.BindingID}); err != nil {
			t.Fatal("nonAndroid cleanup read the absent Android budget", platform, err)
		}
	}
}

// Only the native process and the device reverse carrier are fixtures. Author
// config collection, frozen definition bytes, actual Worker, SQLite intent CAS,
// attempt/listener/route ownership and retirement all use production paths.
type lifecycleCaptureNative struct {
	mu          sync.Mutex
	results     map[string]contracts.NativeNetworkCaptureResult
	operations  map[string]contracts.NativeNetworkCaptureOperation
	events      map[string][]contracts.NativeNetworkCaptureEvent
	calls       map[string]int
	deadlines   map[string][]time.Time
	stopTimeout int64
	stopID      string
	statusIDs   []string
	after       func(context.Context, string) error
	lostStop    bool
}

func newLifecycleCaptureNative() *lifecycleCaptureNative {
	return &lifecycleCaptureNative{results: map[string]contracts.NativeNetworkCaptureResult{}, operations: map[string]contracts.NativeNetworkCaptureOperation{}, events: map[string][]contracts.NativeNetworkCaptureEvent{}, calls: map[string]int{}, deadlines: map[string][]time.Time{}}
}

func (n *lifecycleCaptureNative) record(ctx context.Context, kind string) {
	n.calls[kind]++
	deadline, _ := ctx.Deadline()
	n.deadlines[kind] = append(n.deadlines[kind], deadline)
}

func (n *lifecycleCaptureNative) NetworkCaptureRouting(ctx context.Context, d contracts.Device, _ contracts.NativeNetworkCaptureRoutingRequest) (contracts.NativeNetworkCaptureRoutingResult, error) {
	n.mu.Lock()
	n.record(ctx, "routing")
	n.mu.Unlock()
	return contracts.NativeNetworkCaptureRoutingResult{DeviceID: d.DeviceID, PreparationID: d.PreparationID, DnsAddress: "192.0.2.53:53", UnderlyingNetworkHandle: "12345"}, ctx.Err()
}

func (n *lifecycleCaptureNative) mutate(ctx context.Context, owner contracts.NativeNetworkCaptureOwner, request, kind string, prepare *contracts.NativeNetworkCapturePrepareRequest, timeout int64) (contracts.NativeNetworkCaptureResult, error) {
	n.mu.Lock()
	n.record(ctx, kind)
	r := n.results[owner.CaptureID]
	if prepare != nil {
		r = contracts.NativeNetworkCaptureResult{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: owner.DeviceID, PreparationID: owner.PreparationID, NetworkSessionID: owner.NetworkSessionID, RouteID: owner.RouteID, CaptureID: owner.CaptureID, Generation: owner.Generation, State: "prepared", PlanHash: digest.Hash([]byte("opaque native frozen plan:" + owner.CaptureID)), ActualApps: []contracts.NativeNetworkCaptureApp{}, ProxyAddress: prepare.ProxyAddress, DnsAddress: prepare.DnsAddress, UnderlyingNetworkHandle: prepare.UnderlyingNetworkHandle, EventHighWatermark: "0"}
		for i, app := range prepare.AppIDs {
			uid := int64(10100 + i)
			r.ActualApps = append(r.ActualApps, contracts.NativeNetworkCaptureApp{AppID: app, Uid: &uid})
		}
	}
	switch kind {
	case "start":
		r.State = "active"
	case "stop":
		n.stopTimeout, n.stopID = timeout, request
		r.State, r.TunClosed, r.ProducersRetired = "closed", true, true
	}
	if kind == "start" || kind == "stop" {
		raw := `{"kind":"capture_state","facts":{"state":"` + r.State + `"}}`
		seq := strconv.Itoa(len(n.events[owner.CaptureID]) + 1)
		n.events[owner.CaptureID] = append(n.events[owner.CaptureID], contracts.NativeNetworkCaptureEvent{Sequence: seq, EventJson: raw, Sha256: digest.Hash([]byte(raw))})
		r.EventHighWatermark = seq
	}
	r.Operation = contracts.NativeNetworkCaptureOperation{RequestID: request, Kind: kind, State: "completed"}
	n.operations[request], n.results[owner.CaptureID] = r.Operation, r
	after, lost := n.after, kind == "stop" && n.lostStop
	if lost {
		n.lostStop = false
	}
	n.mu.Unlock()
	if after != nil {
		if err := after(ctx, kind); err != nil {
			return contracts.NativeNetworkCaptureResult{}, err
		}
	}
	if lost {
		return contracts.NativeNetworkCaptureResult{}, &providers.TransportError{Written: true, Cause: errors.New("owned fixture lost Stop reply")}
	}
	return r, ctx.Err()
}

func (n *lifecycleCaptureNative) NetworkCapturePrepare(ctx context.Context, _ contracts.Device, q contracts.NativeNetworkCapturePrepareRequest) (contracts.NativeNetworkCaptureResult, error) {
	return n.mutate(ctx, q.Owner, q.RequestID, "prepare", &q, 0)
}
func (n *lifecycleCaptureNative) NetworkCaptureConsent(ctx context.Context, _ contracts.Device, _ providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureMutationRequest) (contracts.NativeNetworkCaptureResult, error) {
	return n.mutate(ctx, q.Owner, q.RequestID, "consent", nil, 0)
}
func (n *lifecycleCaptureNative) NetworkCaptureStart(ctx context.Context, _ contracts.Device, _ providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureMutationRequest) (contracts.NativeNetworkCaptureResult, error) {
	return n.mutate(ctx, q.Owner, q.RequestID, "start", nil, 0)
}
func (n *lifecycleCaptureNative) NetworkCaptureStop(ctx context.Context, _ contracts.Device, _ providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureStopRequest) (contracts.NativeNetworkCaptureResult, error) {
	return n.mutate(ctx, q.Owner, q.RequestID, "stop", nil, q.TimeoutMs)
}
func (n *lifecycleCaptureNative) NetworkCaptureStatus(ctx context.Context, _ contracts.Device, p providers.NetworkCapturePlan, q contracts.NativeNetworkCaptureStatusRequest) (contracts.NativeNetworkCaptureResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.record(ctx, "status")
	n.statusIDs = append(n.statusIDs, q.RequestID)
	r := n.results[p.Owner.CaptureID]
	r.Operation = n.operations[q.RequestID]
	return r, ctx.Err()
}
func (n *lifecycleCaptureNative) NetworkCaptureEvents(ctx context.Context, _ contracts.Device, q contracts.NativeNetworkCaptureEventsRequest) (contracts.NativeNetworkCaptureEventsResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.record(ctx, "events")
	events := n.events[q.Owner.CaptureID]
	after, _ := strconv.Atoi(q.After)
	end := min(after+int(q.Limit), len(events))
	page := append([]contracts.NativeNetworkCaptureEvent{}, events[after:end]...)
	return contracts.NativeNetworkCaptureEventsResult{ProtocolVersion: contracts.NativeProtocolVersion, Owner: q.Owner, EventHighWatermark: strconv.Itoa(len(events)), Events: page, NextAfter: strconv.Itoa(end)}, ctx.Err()
}

type lifecycleCaptureCarrier struct{ workerNetworkCarrier }

func (lifecycleCaptureCarrier) ProxyPorts(context.Context, contracts.Device) (map[int]bool, error) {
	return map[int]bool{}, nil
}

type lifecycleAttemptFixture struct {
	o      *Orchestrator
	def    workersup.Definition
	run    contracts.Run
	hold   contracts.Hold
	device contracts.Device
	native *lifecycleCaptureNative
}

func newLifecycleAttemptFixture(t *testing.T) *lifecycleAttemptFixture {
	t.Helper()
	return lifecycleAttemptFixtureForAuthor(t, "", "3s")
}

func lifecycleAttemptFixtureForAuthor(t *testing.T, source, testTimeout string) *lifecycleAttemptFixture {
	t.Helper()
	o := authorBudgetFixture(t)
	ws, err := o.Workspace(t.Context(), "w")
	if err != nil {
		t.Fatal(err)
	}
	if source != "" {
		if err := os.WriteFile(filepath.Join(ws.Root, "budget.vilox.ts"), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	config := `import {defineConfig} from '@vilox/test';export default defineConfig({projects:[{name:'budget',platform:'android',deviceIds:['fake-device'],use:{network:{scope:'capture'}}}],mockScopes:{capture:[]},run:{timeouts:{test:'` + testTimeout + `',lifecycleSettle:'7m'}}});`
	if err := os.WriteFile(filepath.Join(ws.Root, "vilox.config.ts"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	def, err := o.Collect(t.Context(), "w", []string{"budget.vilox.ts"}, nil, "budget")
	if err != nil {
		t.Fatal("real config collection", err)
	}
	run := contracts.Run{RunID: store.ID("lifecycle_run"), WorkspaceID: "w", DefinitionHash: def.DefinitionHash, Kind: "regression", DeviceIDs: []string{"fake-device"}, Lifecycle: "running", Assignments: []contracts.RunCellAssignment{{CellID: "lifecycle-cell", DeviceID: "fake-device", State: "pending", AttemptIDs: []string{}}}}
	if err := o.Store.Put(t.Context(), "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	hold, err := o.Authority.Acquire(t.Context(), "w", "fake-device", run.RunID, "run")
	if err != nil {
		t.Fatal(err)
	}
	d, err := o.Authority.Device(t.Context(), "fake-device")
	if err != nil {
		t.Fatal(err)
	}
	d.PreparationID, d.DebugTarget, d.BootIdentity, d.ConnectionGeneration = "lifecycle-prepared", "lifecycle-carrier", "lifecycle-boot", "lifecycle-connection"
	d.Presence.Status = "present"
	preparation := contracts.PreparationRecord{PreparationID: d.PreparationID, WorkspaceID: "w", DeviceID: d.DeviceID, Kind: "native", State: "completed", CandidateDevice: d}
	if err := o.Store.Batch(t.Context(), []store.Doc{{Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "preparation", ID: d.PreparationID, Workspace: "w", Value: preparation}}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	o.Net.Routes = proxyroute.New(o.Store, map[string]proxyroute.Adapter{"android": lifecycleCaptureCarrier{}}, "lifecycle-engine", o.Net.ClaimProxyRoute, o.Net.VerifyProxyListener)
	session, err := o.Net.Open(t.Context(), netplane.Session{WorkspaceID: "w", DeviceID: d.DeviceID, Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "lifecycle-principal"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Net.PrepareProxyRoute(t.Context(), "w", session.SessionID, d, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 18899}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Net.Borrow(t.Context(), "w", session.SessionID, d.DeviceID, run.RunID); err != nil {
		t.Fatal(err)
	}
	run.NetworkSessions = map[string]string{d.DeviceID: session.SessionID}
	if err := o.Store.Put(t.Context(), "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	native := newLifecycleCaptureNative()
	if err := o.Net.ConfigureAndroidCapture(netplane.AndroidCaptureConfig{Adapter: native, EngineInstance: "lifecycle-engine"}); err != nil {
		t.Fatal(err)
	}
	return &lifecycleAttemptFixture{o: o, def: def, run: run, hold: hold, device: d, native: native}
}

func (f *lifecycleAttemptFixture) execute(t *testing.T, ctx context.Context) contracts.Attempt {
	t.Helper()
	return runAttemptForTest(t, f.o, ctx, f.run, f.def, f.def.Manifest[0], f.device, f.hold, attemptNetwork{sessionID: f.run.NetworkSessions[f.device.DeviceID]}, 0, "", "", runCellForTest(t, f.run, f.device.DeviceID))
}

func lifecycleStoredCapture(t *testing.T, f *lifecycleAttemptFixture, attempt string) contracts.AndroidNetworkCapture {
	t.Helper()
	var index struct {
		CaptureID string `json:"captureId"`
	}
	if _, err := f.o.Store.GetInWorkspace(t.Context(), "android_attempt_capture", attempt, "w", &index); err != nil {
		t.Fatal(err)
	}
	var record struct {
		Capture contracts.AndroidNetworkCapture `json:"capture"`
	}
	if _, err := f.o.Store.GetInWorkspace(t.Context(), "android_capture", index.CaptureID, "w", &record); err != nil {
		t.Fatal(err)
	}
	return record.Capture
}

func assertLifecycleCaptureClosed(t *testing.T, f *lifecycleAttemptFixture, a contracts.Attempt) contracts.AndroidNetworkCapture {
	t.Helper()
	c := lifecycleStoredCapture(t, f, a.AttemptID)
	var closure contracts.ResourceClosure
	if _, err := f.o.Store.GetInWorkspace(t.Context(), "closure", c.ResourceID, "w", &closure); err != nil || closure.Status != "closed" || closure.ProofRef == "" || c.State != "closed" || c.EventAfter != c.EventHigh || c.ProofRef != closure.ProofRef {
		t.Fatal("native retirement lacks original-ID/journal proof", c, closure, err)
	}
	return c
}

func lifecycleDiagnostics(t *testing.T, f *lifecycleAttemptFixture, a contracts.Attempt) map[string]string {
	t.Helper()
	stages := map[string]string{}
	for _, id := range a.EvidenceRefs {
		raw, item, release, err := f.o.Evidence.ReadOwned(t.Context(), id, "w")
		if err != nil {
			t.Fatal(err)
		}
		if item.Kind == "attempt_preparation" {
			var data map[string]any
			if err := json.Unmarshal(raw, &data); err != nil {
				release()
				t.Fatal(err)
			}
			stages[data["stage"].(string)] = data["error"].(string)
		}
		release()
	}
	return stages
}

func TestAttemptNetworkLifecycleRealFrozenBudgetAndWorkerRemainIndependent(t *testing.T) {
	f := newLifecycleAttemptFixture(t)
	if got := f.def.Manifest[0].Options.TimeoutMs; got != 3000 {
		t.Fatal("real author timeout was not collected", got)
	}
	// A live source edit cannot replace the already frozen lifecycle budget.
	ws, _ := f.o.Workspace(t.Context(), "w")
	if err := os.WriteFile(filepath.Join(ws.Root, "vilox.config.ts"), []byte(`export default {run:{timeouts:{lifecycleSettle:'1ms'}}};`), 0600); err != nil {
		t.Fatal(err)
	}
	a := f.execute(t, t.Context())
	if a.Lifecycle != "completed" || a.BindingID == "" || len(a.AuthorFailures) != 0 || !a.EvidenceComplete {
		t.Fatal("actual Worker did not run independently after setup context retirement", a, lifecycleDiagnostics(t, f, a))
	}
	c := assertLifecycleCaptureClosed(t, f, a)
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	for _, kind := range []string{"routing", "prepare", "start", "stop"} {
		if f.native.calls[kind] != 1 {
			t.Fatal("unexpected native dispatch", kind, f.native.calls)
		}
		for _, deadline := range f.native.deadlines[kind] {
			if deadline.IsZero() || time.Until(deadline) <= 6*time.Minute || time.Until(deadline) > 7*time.Minute {
				t.Fatal("frozen long lifecycle budget was replaced or clamped", kind, deadline)
			}
		}
	}
	if c.StopIntent.TimeoutMs <= 180000 || c.StopIntent.TimeoutMs > 420000 || c.StopIntent.TimeoutMs != f.native.stopTimeout || f.def.Manifest[0].Options.TimeoutMs != 3000 {
		t.Fatal("setup/cleanup budget changed author execution or native Stop budget", c.StopIntent, f.native.stopTimeout, f.def.Manifest[0].Options)
	}
}

func TestAttemptNetworkLifecycleCancellationRetainsBindingAndUsesIndependentCleanup(t *testing.T) {
	f := newLifecycleAttemptFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.native.after = func(ctx context.Context, kind string) error {
		if kind == "prepare" {
			cancel()
			return ctx.Err()
		}
		return nil
	}
	a := f.execute(t, ctx)
	if a.Lifecycle != "cancelled" || a.BindingID == "" || a.SealedAt == "" || lifecycleDiagnostics(t, f, a)["network.activate"] == "" {
		t.Fatal("original cancellation or partial binding was lost", a)
	}
	c := assertLifecycleCaptureClosed(t, f, a)
	if c.StopIntent.TimeoutMs <= 180000 || c.StopIntent.TimeoutMs > 420000 {
		t.Fatal("cancelled setup escaped or poisoned the independent cleanup budget", c)
	}
	f.native.mu.Lock()
	defer f.native.mu.Unlock()
	if f.native.calls["prepare"] != 1 || f.native.calls["start"] != 0 || f.native.calls["stop"] != 1 || len(f.native.statusIDs) != 1 || f.native.statusIDs[0] != c.PrepareRequestID {
		t.Fatal("cleanup replayed cancelled Prepare instead of original-ID reconciliation", f.native.calls, f.native.statusIDs, c)
	}
}

func TestAttemptNetworkLifecycleLongSetupBudgetDoesNotExtendAuthorTimeout(t *testing.T) {
	f := lifecycleAttemptFixtureForAuthor(t, `import {test} from '@vilox/test';test('bounded author',{requires:{}},async()=>{await new Promise(resolve=>setTimeout(resolve,10000));});`, "1s")
	a := f.execute(t, t.Context())
	if a.Lifecycle != "timed_out" || f.def.Manifest[0].Options.TimeoutMs != 1000 {
		t.Fatal("long native lifecycle budget replaced the actual Worker deadline", a)
	}
	c := assertLifecycleCaptureClosed(t, f, a)
	if c.StopIntent.TimeoutMs <= 180000 || c.StopIntent.TimeoutMs > 420000 {
		t.Fatal("author timeout consumed the independent cleanup declaration", c.StopIntent)
	}
}

func TestAttemptNetworkLifecycleMissingOrInvalidBudgetFailsBeforeNativeAdmission(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
	}{{"missing", nil}, {"invalid", "bad"}, {"zero", "0s"}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLifecycleAttemptFixture(t)
			if tc.value == nil {
				delete(f.def.Config["run"].(map[string]any)["timeouts"].(map[string]any), "lifecycleSettle")
			} else {
				f.def.Config["run"].(map[string]any)["timeouts"].(map[string]any)["lifecycleSettle"] = tc.value
			}
			a := f.execute(t, t.Context())
			if a.Lifecycle != "prepare_failed" || a.BindingID != "" || lifecycleDiagnostics(t, f, a)["network.lifecycle"] != "INVALID_LIFECYCLE_SETTLEMENT_BUDGET" {
				t.Fatal("malformed frozen declaration reached network or author", a)
			}
			f.native.mu.Lock()
			defer f.native.mu.Unlock()
			if len(f.native.calls) != 0 {
				t.Fatal("malformed lifecycle budget dispatched native", f.native.calls)
			}
		})
	}
}

func TestAttemptNetworkLifecycleLostStopKeepsOriginalFrozenIntent(t *testing.T) {
	f := newLifecycleAttemptFixture(t)
	f.native.lostStop = true
	a := f.execute(t, t.Context())
	if a.EvidenceComplete || a.Verdict.Headline == "pass" || lifecycleDiagnostics(t, f, a)["network.cleanup"] != "ANDROID_CAPTURE_UNCONFIRMED" {
		t.Fatal("lost native Stop was washed into complete retirement", a)
	}
	unknown := lifecycleStoredCapture(t, f, a.AttemptID)
	if unknown.State != "unresolved" || unknown.StopIntent.RequestID == "" || unknown.StopIntent.TimeoutMs <= 180000 || unknown.ProofRef != "" {
		t.Fatal("lost Stop lacks frozen original intent", unknown)
	}
	if err := f.o.closeAttemptNetwork(f.run, f.def, a); err != nil {
		t.Fatal("original-ID readback did not close owned native resources", err)
	}
	closed := assertLifecycleCaptureClosed(t, f, a)
	if closed.StopIntent != unknown.StopIntent {
		t.Fatal("later cleanup replaced the native timeout/request", unknown.StopIntent, closed.StopIntent)
	}
	f.native.mu.Lock()
	if f.native.calls["stop"] != 1 || len(f.native.statusIDs) != 1 || f.native.statusIDs[0] != closed.StopIntent.RequestID {
		t.Error("lost Stop was replayed", f.native.calls, f.native.statusIDs)
	}
	f.native.mu.Unlock()
	var sealed contracts.Attempt
	if _, err := f.o.Store.GetInWorkspace(t.Context(), "attempt", a.AttemptID, "w", &sealed); err != nil || sealed.EvidenceComplete || sealed.Verdict.Headline == "pass" || sealed.SealedAt != a.SealedAt {
		t.Fatal("late resource proof rewrote the sealed attempt", sealed, err)
	}
}

func TestAttemptNetworkLifecycleChangedExactRouteRetainsOwnerAndDiagnostic(t *testing.T) {
	f := newLifecycleAttemptFixture(t)
	var original contracts.ProxyRoute
	f.native.after = func(ctx context.Context, kind string) error {
		if kind != "start" {
			return nil
		}
		f.native.mu.Lock()
		var routeID string
		for _, result := range f.native.results {
			routeID = result.RouteID
		}
		f.native.mu.Unlock()
		if _, err := f.o.Store.GetInWorkspace(ctx, "proxy_route", routeID, "w", &original); err != nil {
			return err
		}
		changed := original
		changed.Platform = "ios"
		return f.o.Store.Put(ctx, "proxy_route", routeID, "w", changed)
	}
	a := f.execute(t, t.Context())
	if a.EvidenceComplete || a.Verdict.Headline == "pass" || lifecycleDiagnostics(t, f, a)["network.cleanup"] != "ANDROID_CAPTURE_ROUTE_CHANGED" {
		t.Fatal("malformed exact route was mistaken for a nonAndroid no-op", a, lifecycleDiagnostics(t, f, a))
	}
	capture := lifecycleStoredCapture(t, f, a.AttemptID)
	var closure contracts.ResourceClosure
	if _, err := f.o.Store.GetInWorkspace(t.Context(), "closure", capture.ResourceID, "w", &closure); err != nil || closure.Status == "closed" || closure.ProofRef != "" {
		t.Fatal("changed route falsely retired the native owner", closure, err)
	}
	f.native.mu.Lock()
	if f.native.calls["stop"] != 0 {
		t.Error("changed route dispatched native Stop", f.native.calls)
	}
	f.native.mu.Unlock()
	// Retire this fixture through the restored exact owner and original IDs.
	if err := f.o.Store.Put(t.Context(), "proxy_route", original.RouteID, "w", original); err != nil {
		t.Fatal(err)
	}
	if err := f.o.closeAttemptNetwork(f.run, f.def, a); err != nil {
		t.Fatal(err)
	}
	assertLifecycleCaptureClosed(t, f, a)
}
