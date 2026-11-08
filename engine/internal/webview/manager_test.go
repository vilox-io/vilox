package webview

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"sync"
	"testing"
)

// Explicit protocol doubles exercise Engine admission/evidence boundaries.
// They are not an Android, Harmony or iOS capability receipt.
type protocolDouble struct {
	mu               sync.Mutex
	calls, mutations int
	unknown          bool
	phase            string
	mutationHook     func()
	closeCount       int
	closeErr         error
}

func (p *protocolDouble) FrameDocument(context.Context, string) (FrameDocument, error) {
	return FrameDocument{Page: p, ObjectID: "frame-document", FrameID: "frame", ContextID: "context"}, nil
}
func (p *protocolDouble) ValidateFrame(context.Context, string, FrameDocument) error { return nil }

func (p *protocolDouble) Call(_ context.Context, method string, params map[string]any, mutation bool) (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if mutation {
		p.mutations++
		if p.mutationHook != nil {
			p.mutationHook()
		}
		if p.unknown {
			return nil, &DispatchError{Sent: true, Code: "test reply lost"}
		}
		phase := p.phase
		if phase == "" {
			phase = "completed"
		}
		return json.Marshal(map[string]any{"result": map[string]any{"value": map[string]any{"phase": phase}}})
	}
	if method == "Runtime.releaseObject" {
		return json.RawMessage(`{}`), nil
	}
	if method == "Runtime.evaluate" {
		return json.RawMessage(`{"result":{"objectId":"document"}}`), nil
	}
	function, _ := params["functionDeclaration"].(string)
	if function == resolveRootFunction {
		return json.RawMessage(`{"result":{"objectId":"root"}}`), nil
	}
	if function == inspectFunction {
		return json.RawMessage(`{"result":{"objectId":"capture-object"}}`), nil
	}
	return json.RawMessage(`{"result":{"value":{"complete":true,"total":1,"elements":[{"nodeId":"","tag":"INPUT","id":"name","text":"","textComplete":true,"value":"Vilox","valueAvailable":true,"enabled":true,"visible":true,"editable":true,"focused":true,"bounds":{"x":2,"y":3,"width":100,"height":40}}]}}}`), nil
}
func (p *protocolDouble) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closeCount++
	return p.closeErr
}

type browserDouble struct {
	verifyHook func() error
	page       *protocolDouble
	owner      Owner
	closeErr   error
	closed     bool
	closeCount int
	closeHook  func() error
	attachPage func() Page
}

func (b *browserDouble) Verify(context.Context) (Owner, error) {
	if b.verifyHook != nil {
		if err := b.verifyHook(); err != nil {
			return Owner{}, err
		}
	}
	return b.owner, nil
}
func (b *browserDouble) Targets(ctx context.Context) (Inventory, error) {
	before, err := b.Verify(ctx)
	if err != nil {
		return Inventory{}, err
	}
	after, err := b.Verify(ctx)
	if err != nil {
		return Inventory{}, err
	}
	if before != after {
		return Inventory{}, errors.New("WEBVIEW_APP_OWNER_CHANGED")
	}
	return Inventory{Owner: after, Targets: []Target{{TargetID: "page", App: b.owner.App, URL: "https://fixture.invalid/", Title: "fixture"}}}, nil
}
func (b *browserDouble) Attach(context.Context, Inventory, string) (Page, error) {
	if b.attachPage != nil {
		return b.attachPage(), nil
	}
	return b.page, nil
}
func (b *browserDouble) Close() error {
	b.closed = true
	b.closeCount++
	if b.closeHook != nil {
		if err := b.closeHook(); err != nil {
			return err
		}
	}
	return b.closeErr
}

type adapterDouble struct{ browsers map[string]*browserDouble }

func (a adapterDouble) Open(_ context.Context, d contracts.Device, _ string, _ Options, _ Resources) (Browser, error) {
	return a.browsers[d.DeviceID], nil
}

func managerFixture(t *testing.T) (*Manager, *store.Store, Scope, contracts.Device, NativeAnchor, *browserDouble) {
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
	scope := Scope{WorkspaceID: "w", HoldID: "h", OwnerID: "owner", OwnerScope: "manual", App: "dev.vilox.demo"}
	d := contracts.Device{DeviceID: "device", Platform: "android", HoldID: "h", Epoch: "1", SessionID: "native"}
	obs := NativeAnchor{AnchorID: "anchor", WorkspaceID: scope.WorkspaceID, HoldID: scope.HoldID, OwnerID: scope.OwnerID, DeviceID: d.DeviceID, AppContext: scope.App, Epoch: d.Epoch, SessionID: d.SessionID, InputStateHash: "initial"}
	for _, doc := range []store.Doc{{Kind: "workspace", ID: "w", Workspace: "w", Value: contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": scope.App}, Policy: map[string]any{"secretRefs": []string{}}, Evidence: map[string]any{}}}, {Kind: "hold", ID: "h", Workspace: "w", Value: contracts.Hold{HoldID: "h", DeviceID: d.DeviceID, OwnerID: "owner", State: "active"}}, {Kind: "device", ID: d.DeviceID, Value: d}} {
		if err := db.Put(ctx, doc.Kind, doc.ID, doc.Workspace, doc.Value); err != nil {
			t.Fatal(err)
		}
	}
	browser := &browserDouble{page: &protocolDouble{}, owner: Owner{App: scope.App, ProcessID: "10", ProcessStart: "100", Proof: "verified-native-fixture"}}
	manager := New(db, ev, map[string]Adapter{"android": adapterDouble{map[string]*browserDouble{d.DeviceID: browser}}})
	t.Cleanup(func() { _, _ = manager.CloseOwner(context.Background(), scope.WorkspaceID, scope.OwnerID) })
	return manager, db, scope, d, obs, browser
}
func bindAndInspect(t *testing.T, m *Manager, s Scope, d contracts.Device, obs NativeAnchor) (Binding, Inspection) {
	t.Helper()
	binding, err := m.Bind(context.Background(), s, d, obs, BindRequest{URL: "https://fixture.invalid/"})
	if err != nil {
		t.Fatal(err)
	}
	inspection, err := m.Inspect(context.Background(), s, d, obs, InspectRequest{ContextID: binding.ContextID, Selector: Selector{Steps: []SelectorStep{{Kind: "testId", Value: "web-name"}}}})
	if err != nil {
		t.Fatal(err)
	}
	return binding, inspection
}
func admittedWebCommand(t *testing.T, db *store.Store, s Scope, d contracts.Device, obs NativeAnchor, inspection Inspection) (contracts.Device, contracts.NativeCommand) {
	t.Helper()
	ctx := context.Background()
	id := store.ID("input")
	d.ActiveInputID = id
	command := contracts.NativeCommand{RequestID: id, SessionID: d.SessionID, Operation: "web.click", Params: map[string]any{"app": s.App, "contextId": inspection.Binding.ContextID, "captureId": inspection.CaptureID, "selector": Selector{Steps: []SelectorStep{{Kind: "testId", Value: "web-name"}}}}}
	input := contracts.NativeInput{InputID: id, PayloadHash: "payload", OwnerID: s.OwnerID, AttemptID: s.AttemptID, DeviceID: d.DeviceID, Operation: command.Operation, CertaintyMode: "verified_tool_receipt", StudioState: "dispatching", Settlement: "unknown_maybe_dispatched"}
	if err := db.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "input", id, s.WorkspaceID, input); err != nil {
		t.Fatal(err)
	}
	return d, command
}

func TestManagerRequiresAuthorityAdmissionAndRecordsRealDOMEvidence(t *testing.T) {
	m, db, scope, d, obs, browser := managerFixture(t)
	_, inspection := bindAndInspect(t, m, scope, d, obs)
	if inspection.EvidenceRef == "" || inspection.Binding.NativeAnchorID != obs.AnchorID {
		t.Fatal(inspection)
	}
	body, _, err := evidenceRead(t, m.evidence, context.Background(), inspection.EvidenceRef, scope.WorkspaceID, "test", false)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if json.Unmarshal(body, &payload) != nil || payload["version"] != float64(1) || payload["evidenceRef"] != nil {
		t.Fatal(string(body))
	}
	_, command := admittedWebCommand(t, db, scope, d, obs, inspection)
	// A direct call with the unadmitted Device snapshot has no ActiveInputID.
	receipt, err := m.Execute(context.Background(), d, command, obs)
	if err != nil || receipt.Outcome != "rejected_before_effect" || browser.page.mutations != 0 {
		t.Fatal(receipt, err)
	}
	d.ActiveInputID = command.RequestID
	receipt, err = m.Execute(context.Background(), d, command, obs)
	if err != nil || receipt.Outcome != "native_settled_ok" || receipt.Source != "verified_tool_receipt" || receipt.Seq != "" || browser.page.mutations != 1 {
		t.Fatal(receipt, err)
	}
	ref, err := m.EvidenceForInput(context.Background(), scope.WorkspaceID, command.RequestID)
	if err != nil || ref == "" {
		t.Fatal(ref, err)
	}
}
func TestManagerCannotReadAcrossAppOrEpochChange(t *testing.T) {
	m, db, scope, d, obs, browser := managerFixture(t)
	binding, _ := bindAndInspect(t, m, scope, d, obs)
	calls := browser.page.calls
	browser.owner.App = "other.app"
	if _, err := m.Inspect(context.Background(), scope, d, obs, InspectRequest{ContextID: binding.ContextID, Selector: Selector{Steps: []SelectorStep{{Kind: "css", Value: "*"}}}}); err == nil || browser.page.calls != calls {
		t.Fatal("cross-App read reached protocol", err)
	}
	browser.owner.App = scope.App
	current := d
	current.Epoch = "2"
	if err := db.Put(context.Background(), "device", d.DeviceID, "", current); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Inspect(context.Background(), scope, d, obs, InspectRequest{ContextID: binding.ContextID, Selector: Selector{Steps: []SelectorStep{{Kind: "css", Value: "*"}}}}); err == nil || browser.page.calls != calls {
		t.Fatal("stale epoch read reached protocol", err)
	}
}
func TestUnknownDOMToolResultCannotBecomeDeviceJournalSettlement(t *testing.T) {
	m, db, scope, d, obs, browser := managerFixture(t)
	_, inspection := bindAndInspect(t, m, scope, d, obs)
	d, command := admittedWebCommand(t, db, scope, d, obs, inspection)
	browser.page.unknown = true
	receipt, err := m.Execute(context.Background(), d, command, obs)
	if err == nil || !WasSent(err) || receipt.Outcome != "" || receipt.Seq != "" || browser.page.mutations != 1 {
		t.Fatal(receipt, err)
	}
}

func TestCompletedDOMReplySurvivesCallerCancellationAndSubsequentAppChange(t *testing.T) {
	m, db, scope, d, obs, browser := managerFixture(t)
	_, inspection := bindAndInspect(t, m, scope, d, obs)
	d, command := admittedWebCommand(t, db, scope, d, obs, inspection)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	browser.page.mutationHook = func() {
		cancel()
		browser.owner.App = "next.app"
	}
	receipt, err := m.Execute(ctx, d, command, obs)
	if err != nil || receipt.Outcome != "native_settled_ok" || receipt.TerminalBasis == "" || browser.page.mutations != 1 {
		t.Fatal("known synchronous completion was discarded", receipt, err)
	}
	if _, err := m.EvidenceForInput(context.Background(), scope.WorkspaceID, command.RequestID); err != nil {
		t.Fatal("completion was not durable", err)
	}
	// This reply is not an authorization to use an App whose identity changed.
	if _, err := m.Inspect(context.Background(), scope, d, obs, InspectRequest{ContextID: inspection.Binding.ContextID, Selector: Selector{Steps: []SelectorStep{{Kind: "testId", Value: "web-name"}}}}); err == nil {
		t.Fatal("past completion authorized a changed App context")
	}
}
func TestCloseFailureRemainsDurableAndCritical(t *testing.T) {
	m, db, scope, d, obs, browser := managerFixture(t)
	bindAndInspect(t, m, scope, d, obs)
	browser.closeErr = errors.New("forward ownership changed")
	closures, err := m.CloseDeviceOwner(context.Background(), scope.WorkspaceID, scope.OwnerID, d.DeviceID)
	if err == nil || len(closures) != 1 || closures[0].Status != "unresolved" || !closures[0].Critical {
		t.Fatal(closures, err)
	}
	var saved contracts.ResourceClosure
	if _, err := db.Get(context.Background(), "closure", closures[0].ResourceID, &saved); err != nil || saved.Status != "unresolved" {
		t.Fatal(saved, err)
	}
}

func TestDeviceCancellationAndEngineCloseKeepIndependentOwnersHonest(t *testing.T) {
	m, db, s, d, obs, first := managerFixture(t)
	firstBinding, _ := bindAndInspect(t, m, s, d, obs)
	secondScope := s
	secondScope.HoldID = "second-hold"
	secondDevice := d
	secondDevice.DeviceID = "second-device"
	secondDevice.HoldID = secondScope.HoldID
	secondObservation := obs
	secondObservation.DeviceID, secondObservation.HoldID = secondDevice.DeviceID, secondDevice.HoldID
	secondObservation.AnchorID = "second-observation"
	second := &browserDouble{page: &protocolDouble{}, owner: Owner{App: s.App, ProcessID: "20", ProcessStart: "200", Proof: "second-native-fixture"}}
	adapter := m.adapters["android"].(adapterDouble)
	adapter.browsers[secondDevice.DeviceID] = second
	ctx := context.Background()
	if err := db.Put(ctx, "hold", secondScope.HoldID, s.WorkspaceID, contracts.Hold{HoldID: secondScope.HoldID, OwnerID: s.OwnerID, DeviceID: secondDevice.DeviceID, State: "active"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "device", secondDevice.DeviceID, "", secondDevice); err != nil {
		t.Fatal(err)
	}
	secondBinding, _ := bindAndInspect(t, m, secondScope, secondDevice, secondObservation)
	if _, err := m.CloseDeviceOwner(ctx, s.WorkspaceID, s.OwnerID, d.DeviceID); err != nil {
		t.Fatal(err)
	}
	if !first.closed || second.closed {
		t.Fatal("device cancellation closed a neighbour", first.closed, second.closed)
	}
	if _, err := m.Inspect(ctx, s, d, obs, InspectRequest{ContextID: firstBinding.ContextID, Selector: testID("web-name")}); err == nil {
		t.Fatal("cancelled device admitted a read")
	}
	if _, err := m.Inspect(ctx, secondScope, secondDevice, secondObservation, InspectRequest{ContextID: secondBinding.ContextID, Selector: testID("web-name")}); err != nil {
		t.Fatal("neighbouring device stopped", err)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if !second.closed {
		t.Fatal("Engine close left a registered browser producer alive")
	}
	if _, err := m.Bind(ctx, secondScope, secondDevice, secondObservation, BindRequest{URL: "https://fixture.invalid/"}); err == nil {
		t.Fatal("new context opened during shutdown")
	}
	if err := db.Put(ctx, "test-marker", "database-still-open", s.WorkspaceID, map[string]any{"ok": true}); err != nil {
		t.Fatal("Manager closed its owner's DB", err)
	}
}

func TestPlatformReadFailureIsNotReportedAsChangedWebOwner(t *testing.T) {
	for _, operation := range []string{"targets", "bind", "inspect"} {
		t.Run(operation, func(t *testing.T) {
			m, _, scope, d, obs, browser := managerFixture(t)
			platformError := errors.New("ANDROID_WEBVIEW_SOCKET_OWNER_UNCONFIRMED")
			var binding Binding
			if operation == "inspect" {
				binding, _ = bindAndInspect(t, m, scope, d, obs)
			}
			reads := 0
			browser.verifyHook = func() error {
				reads++
				if reads == 2 || operation == "inspect" {
					return platformError
				}
				return nil
			}
			var err error
			switch operation {
			case "targets":
				_, err = m.Targets(context.Background(), scope, d, obs)
			case "bind":
				_, err = m.Bind(context.Background(), scope, d, obs, BindRequest{URL: "https://fixture.invalid/"})
			case "inspect":
				_, err = m.Inspect(context.Background(), scope, d, obs, InspectRequest{ContextID: binding.ContextID, Selector: Selector{Steps: []SelectorStep{{Kind: "testId", Value: "web-name"}}}})
			}
			if !errors.Is(err, platformError) {
				t.Fatal("platform read diagnosis lost", err)
			}
			if browser.page.mutations != 0 {
				t.Fatal("failed read admitted input")
			}
		})
	}
}
func TestCDPOwnerVerificationRetainsPlatformError(t *testing.T) {
	platformError := errors.New("ANDROID_WEBVIEW_FOREGROUND_UNCONFIRMED")
	b, err := NewCDPBrowser("http://127.0.0.1:12345", "dev.vilox.demo", func(context.Context) (Owner, error) { return Owner{}, platformError }, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.Verify(context.Background()); !errors.Is(err, platformError) {
		t.Fatal("platform read diagnosis lost", err)
	}
}

type explicitPortAdapter struct {
	browser Browser
	port    int
}

func (a *explicitPortAdapter) Open(_ context.Context, _ contracts.Device, _ string, options Options, _ Resources) (Browser, error) {
	a.port = options.DebugPort
	return a.browser, nil
}
func TestExplicitDebuggerPortSelectsTransportWithoutChangingTheBoundOwner(t *testing.T) {
	m, _, scope, device, observation, browser := managerFixture(t)
	adapter := &explicitPortAdapter{browser: browser}
	m.adapters[device.Platform] = adapter
	binding, err := m.Bind(context.Background(), scope, device, observation, BindRequest{URL: "https://fixture.invalid/", DebugPort: 9222})
	if err != nil || adapter.port != 9222 {
		t.Fatal(binding, adapter.port, err)
	}
	if _, err := m.Inspect(context.Background(), scope, device, observation, InspectRequest{ContextID: binding.ContextID, Selector: Selector{Steps: []SelectorStep{{Kind: "testId", Value: "web-name"}}}}); err != nil {
		t.Fatal("inspect required restating connection setup", err)
	}
	scope.DebugPort = 9333
	if _, err := m.Bind(context.Background(), scope, device, observation, BindRequest{URL: binding.URL, DebugPort: 9222}); err == nil || err.Error() != "WEBVIEW_DEBUG_PORT_CONFLICT" {
		t.Fatal("frozen App port was silently overridden", err)
	}
}

func TestEmptyDebuggerDiscoveryIsNotCachedOrConfusedWithFailure(t *testing.T) {
	m, _, scope, d, anchor, browser := managerFixture(t)
	calls := 0
	m.adapters[d.Platform] = browserOpenAdapter(func(context.Context, contracts.Device, string, Options, Resources) (Browser, error) {
		calls++
		if calls == 1 {
			return nil, ErrNoTargets
		}
		return browser, nil
	})
	targets, err := m.Targets(context.Background(), scope, d, anchor)
	if err != nil || len(targets) != 0 || len(m.allBrowsers) != 0 {
		t.Fatal("empty platform discovery became a failed/cached browser", targets, err)
	}
	targets, err = m.Targets(context.Background(), scope, d, anchor)
	if err != nil || len(targets) != 1 || calls != 2 {
		t.Fatal("later actual debugger was not discoverable", targets, err, calls)
	}
	other, _, s2, d2, a2, _ := managerFixture(t)
	failure := errors.New("platform inventory denied")
	other.adapters[d2.Platform] = browserOpenAdapter(func(context.Context, contracts.Device, string, Options, Resources) (Browser, error) {
		return nil, failure
	})
	if _, err := other.Targets(context.Background(), s2, d2, a2); !errors.Is(err, failure) {
		t.Fatal("platform failure was converted to empty discovery", err)
	}
}
