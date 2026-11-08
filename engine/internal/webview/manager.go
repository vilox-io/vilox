package webview

import (
	"context"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"time"
)

type browserOwner struct {
	scope    Scope
	device   contracts.Device
	browser  Browser
	owner    Owner
	closed   bool
	mu       sync.Mutex
	pins     []evidencePin
	pages    map[string]*pageOwner
	closeErr error
	resource string
}
type evidencePin struct {
	attempt string
	release func()
}
type pageOwner struct {
	page     Page
	targetID string
	attempt  string
	closed   bool
	closeErr error
}
type captured struct {
	inspection     Inspection
	selector       Selector
	objectID       string
	inputStateHash string
}

type boundContext struct {
	scope                      Scope
	binding                    Binding
	owner                      *browserOwner
	page                       Page
	pageKey                    string
	documentObject, rootObject string
	documentURL                string
	localRoots                 []Root
	frames                     []frameBoundary
	mu                         sync.Mutex
	captures                   map[string]captured
	order                      []string
}
type Manager struct {
	db             *store.Store
	evidence       *evidence.Store
	adapters       map[string]Adapter
	mu             sync.Mutex
	openings       map[string]*browserOpening
	browsers       map[string]*browserOwner
	allBrowsers    map[*browserOwner]struct{}
	bindings       map[string]*boundContext
	closed         map[string]bool
	closedAttempts map[string]bool
	known          map[string]struct {
		scope  Scope
		device contracts.Device
	}
	shuttingDown bool
}

func New(db *store.Store, ev *evidence.Store, adapters map[string]Adapter) *Manager {
	return &Manager{db: db, evidence: ev, adapters: adapters, openings: map[string]*browserOpening{}, browsers: map[string]*browserOwner{}, allBrowsers: map[*browserOwner]struct{}{}, bindings: map[string]*boundContext{}, closed: map[string]bool{}, closedAttempts: map[string]bool{}, known: map[string]struct {
		scope  Scope
		device contracts.Device
	}{}}
}
func ownerKey(scope Scope) string { return scope.WorkspaceID + "\x00" + scope.OwnerID }
func browserKey(scope Scope, device string) string {
	return ownerKey(scope) + "\x00" + scope.HoldID + "\x00" + scope.AttemptID + "\x00" + device + "\x00" + scope.App
}
func sameScope(a, b Scope) bool {
	// The port selects a verified App debugger transport, not a separate
	// authorization owner. A bound context retains its actual browser/port;
	// inspect/action callers need only the same workspace, App and attempt.
	a.DebugPort, b.DebugPort = 0, 0
	return a == b
}
func attemptKey(workspace, attempt string) string { return workspace + "\x00" + attempt }

// Caller holds m.mu. No remote operation or owner lock is taken while m.mu is held.
func (m *Manager) scopeClosed(s Scope, device string) bool {
	return m.shuttingDown || m.closed[ownerKey(s)] || m.closed[ownerKey(s)+"\x00"+device] || s.AttemptID != "" && m.closedAttempts[attemptKey(s.WorkspaceID, s.AttemptID)]
}

func (m *Manager) validate(ctx context.Context, s Scope, d contracts.Device, anchor NativeAnchor, allowActive bool) error {
	if m.db == nil || m.evidence == nil || s.WorkspaceID == "" || s.HoldID == "" || s.OwnerID == "" || s.App == "" || d.DeviceID == "" {
		return errors.New("WEBVIEW_ENGINE_SCOPE_REQUIRED")
	}
	m.mu.Lock()
	closed := m.scopeClosed(s, d.DeviceID)
	m.mu.Unlock()
	if closed {
		return errors.New("WEBVIEW_OWNER_OR_ATTEMPT_CLOSED")
	}
	var hold contracts.Hold
	if _, err := m.db.GetInWorkspace(ctx, "hold", s.HoldID, s.WorkspaceID, &hold); err != nil || hold.OwnerID != s.OwnerID || hold.DeviceID != d.DeviceID || hold.State != "active" {
		return errors.New("WEBVIEW_HOLD_CHANGED")
	}
	var current contracts.Device
	if _, err := m.db.Get(ctx, "device", d.DeviceID, &current); err != nil || current.HoldID != s.HoldID || current.Epoch != d.Epoch || current.SessionID != d.SessionID || current.Fenced || !allowActive && current.ActiveInputID != "" {
		return errors.New("WEBVIEW_DEVICE_CONTEXT_CHANGED")
	}
	if anchor.AnchorID == "" || anchor.WorkspaceID != s.WorkspaceID || anchor.HoldID != s.HoldID || anchor.OwnerID != s.OwnerID || anchor.DeviceID != d.DeviceID || anchor.AppContext != s.App || anchor.Epoch != d.Epoch || anchor.SessionID != d.SessionID || anchor.InputStateHash == "" {
		return errors.New("WEBVIEW_NATIVE_ANCHOR_REQUIRED")
	}
	if s.AttemptID != "" {
		var attempt contracts.Attempt
		if _, err := m.db.GetInWorkspace(ctx, "attempt", s.AttemptID, s.WorkspaceID, &attempt); err != nil || attempt.HoldID != s.HoldID || attempt.DeviceID != d.DeviceID || attempt.Lifecycle != "running" || attempt.SealedAt != "" {
			return errors.New("WEBVIEW_ATTEMPT_NOT_RUNNING")
		}
	}
	return nil
}
func (m *Manager) browser(ctx context.Context, s Scope, d contracts.Device, freshBind bool) (*browserOwner, error) {
	// Only this exact browser's setup is serialized. Other devices must not
	// wait for its platform debugger or route, including during retirement.
	leave, err := m.beginBrowserOpen(ctx, s, d)
	if err != nil {
		return nil, err
	}
	defer leave()
	m.mu.Lock()
	if m.scopeClosed(s, d.DeviceID) {
		m.mu.Unlock()
		return nil, errors.New("WEBVIEW_OWNER_CLOSED")
	}
	key := browserKey(s, d.DeviceID)
	value := m.browsers[key]
	adapter := m.adapters[d.Platform]
	m.mu.Unlock()
	if value != nil {
		if !freshBind {
			return value, nil
		}
		value.mu.Lock()
		owner, err := value.browser.Verify(ctx)
		unchanged := !value.closed && err == nil && owner == value.owner && value.device.Epoch == d.Epoch && value.device.SessionID == d.SessionID && value.scope.DebugPort == s.DebugPort
		if !unchanged {
			err = m.closeBrowser(value)
		}
		value.mu.Unlock()
		if unchanged {
			return value, nil
		}
		if err != nil {
			return nil, errors.Join(errors.New("WEBVIEW_PREVIOUS_BROWSER_CLOSURE_UNCONFIRMED"), err)
		}
		// An explicit new bind after a fresh native anchor may establish a
		// restarted App. Existing contexts keep their old, now closed owner.
	}
	if adapter == nil {
		return nil, errors.New("WEBVIEW_PLATFORM_UNAVAILABLE")
	}
	sink := &resourceSink{manager: m, scope: s, device: d}
	resource, err := sink.Prepare(ctx, "browser", map[string]any{"platform": d.Platform, "app": s.App, "sessionId": d.SessionID, "epoch": d.Epoch})
	if err != nil {
		return nil, err
	}
	browser, err := adapter.Open(ctx, d, s.App, Options{DebugPort: s.DebugPort}, sink)
	if err != nil {
		if closeErr := sink.Closed(context.Background(), resource, "browser-setup-returned-before-context"); closeErr != nil {
			return nil, fmt.Errorf("WEBVIEW_SETUP_CLOSURE_UNCONFIRMED: %w", closeErr)
		}
		return nil, err
	}
	owner, err := browser.Verify(ctx)
	if err != nil {
		if closeErr := browser.Close(); closeErr == nil {
			_ = sink.Closed(context.Background(), resource, "browser-setup-rejected-and-transport-closed")
		}
		return nil, err
	}
	value = &browserOwner{scope: s, device: d, browser: browser, owner: owner, resource: resource, pages: map[string]*pageOwner{}}
	m.mu.Lock()
	m.browsers[key] = value
	m.allBrowsers[value] = struct{}{}
	m.mu.Unlock()
	return value, nil
}
func (m *Manager) Targets(ctx context.Context, s Scope, d contracts.Device, anchor NativeAnchor) ([]Target, error) {
	if err := m.validate(ctx, s, d, anchor, false); err != nil {
		return nil, err
	}
	browser, err := m.browser(ctx, s, d, false)
	if err != nil {
		if errors.Is(err, ErrNoTargets) {
			return []Target{}, m.validate(ctx, s, d, anchor, false)
		}
		return nil, err
	}
	browser.mu.Lock()
	defer browser.mu.Unlock()
	if browser.closed {
		return nil, errors.New("WEBVIEW_OWNER_CLOSED")
	}
	inventory, err := browser.browser.Targets(ctx)
	if err != nil {
		return nil, err
	}
	if inventory.Owner != browser.owner {
		return nil, errors.New("WEBVIEW_APP_OWNER_CHANGED")
	}
	for _, target := range inventory.Targets {
		if target.App != s.App || contracts.Validate("WebTarget", target) != nil {
			return nil, errors.New("WEBVIEW_CROSS_APP_TARGET_REJECTED")
		}
	}
	if err := m.validate(ctx, s, d, anchor, false); err != nil {
		return nil, err
	}
	return inventory.Targets, nil
}

func (m *Manager) Bind(ctx context.Context, s Scope, d contracts.Device, anchor NativeAnchor, request BindRequest) (Binding, error) {
	if request.DebugPort != 0 {
		if request.DebugPort < 1025 || request.DebugPort > 65535 || s.DebugPort != 0 && s.DebugPort != int(request.DebugPort) {
			return Binding{}, errors.New("WEBVIEW_DEBUG_PORT_CONFLICT")
		}
		s.DebugPort = int(request.DebugPort)
	}
	if err := m.validate(ctx, s, d, anchor, false); err != nil {
		return Binding{}, err
	}
	if request.URL == "" || len(request.URL) > 16384 || validateRoots(request.RootPath) != nil {
		return Binding{}, errors.New("WEBVIEW_BINDING_INVALID")
	}
	request.RootPath = append([]Root{}, request.RootPath...)
	browser, err := m.browser(ctx, s, d, request.ParentContextID == "")
	if err != nil {
		return Binding{}, err
	}
	browser.mu.Lock()
	defer browser.mu.Unlock()
	if err := m.validate(ctx, s, d, anchor, false); err != nil {
		return Binding{}, err
	}
	if browser.closed {
		return Binding{}, errors.New("WEBVIEW_APP_OWNER_CHANGED")
	}
	var before Owner
	var page Page
	var document, documentID, targetID, pageKey string
	documentURL := request.URL
	localRoots := []Root{}
	frames := []frameBoundary{}
	roots := request.RootPath
	if request.ParentContextID != "" {
		before, err = browser.browser.Verify(ctx)
		if err != nil {
			return Binding{}, err
		}
		if before != browser.owner {
			return Binding{}, errors.New("WEBVIEW_APP_OWNER_CHANGED")
		}
		parent, err := m.entry(s, d, request.ParentContextID)
		if err != nil || parent.owner != browser || parent.binding.URL != request.URL || request.TargetID != "" && request.TargetID != parent.binding.TargetID {
			return Binding{}, errors.New("WEBVIEW_PARENT_CONTEXT_CHANGED")
		}
		if len(request.RootPath) <= len(parent.binding.RootPath) || !reflect.DeepEqual(request.RootPath[:len(parent.binding.RootPath)], parent.binding.RootPath) {
			return Binding{}, errors.New("WEBVIEW_PARENT_ROOT_PATH_CHANGED")
		}
		if err := validateFrameChain(ctx, parent.frames); err != nil {
			return Binding{}, err
		}
		page, document, documentID, targetID, pageKey = parent.page, parent.documentObject, parent.binding.DocumentID, parent.binding.TargetID, parent.pageKey
		documentURL, localRoots, frames = parent.documentURL, append([]Root{}, parent.localRoots...), append([]frameBoundary{}, parent.frames...)
		roots = request.RootPath[len(parent.binding.RootPath):]
	} else {
		inventory, err := browser.browser.Targets(ctx)
		if err != nil {
			return Binding{}, err
		}
		before = inventory.Owner
		if before != browser.owner {
			return Binding{}, errors.New("WEBVIEW_APP_OWNER_CHANGED")
		}
		matches := []Target{}
		for _, target := range inventory.Targets {
			if contracts.Validate("WebTarget", target) != nil {
				return Binding{}, errors.New("WEBVIEW_TARGET_CONTRACT_INVALID")
			}
			// A supplied page identity selects the target. Its expected URL is
			// checked against the live Document below, not discovery metadata:
			// WebKit's listing can retain the pre-fragment-navigation URL.
			matchesTarget := target.URL == request.URL
			if request.TargetID != "" {
				matchesTarget = target.TargetID == request.TargetID
			}
			if target.App == s.App && matchesTarget {
				matches = append(matches, target)
			}
		}
		if len(matches) != 1 {
			return Binding{}, errors.New("WEBVIEW_TARGET_MISSING_OR_AMBIGUOUS")
		}
		targetID = matches[0].TargetID
		// A document binding is shorter lived than its page connection. Reuse
		// the owned debugger when navigation only replaces the document/root.
		for key, owned := range browser.pages {
			if owned.targetID == targetID && owned.attempt == s.AttemptID && !owned.closed {
				page, pageKey = owned.page, key
				break
			}
		}
		if page == nil {
			// The same owner-verified inventory supplies the private protocol
			// descriptor. The final Verify below encloses actual attachment and
			// document/root resolution before publishing this binding.
			page, err = browser.browser.Attach(ctx, inventory, targetID)
			if err != nil {
				return Binding{}, err
			}
			pageKey = store.ID("web-page")
			browser.pages[pageKey] = &pageOwner{page: page, targetID: targetID, attempt: s.AttemptID}
		}
		raw, err := page.Call(ctx, "Runtime.evaluate", map[string]any{"expression": "document", "returnByValue": false, "objectGroup": "vilox"}, false)
		if err != nil {
			return Binding{}, err
		}
		document, err = remoteObject(raw)
		if err != nil {
			return Binding{}, err
		}
		documentID = store.ID("document")
	}
	previousFrames := len(frames)
	page, document, documentURL, root, localRoots, frames, err := bindRoots(ctx, page, document, documentURL, localRoots, frames, roots)
	if err != nil {
		return Binding{}, err
	}
	if len(frames) != previousFrames {
		documentID = store.ID("document")
	}
	after, err := browser.browser.Verify(ctx)
	if err != nil {
		return Binding{}, err
	}
	if before != after {
		return Binding{}, errors.New("WEBVIEW_APP_OWNER_CHANGED")
	}
	if err := m.validate(ctx, s, d, anchor, false); err != nil {
		return Binding{}, err
	}
	binding := Binding{ContextID: store.ID("web"), DeviceID: d.DeviceID, App: s.App, TargetID: targetID, URL: request.URL, DocumentID: documentID, RootPath: append([]Root{}, request.RootPath...), Epoch: d.Epoch, SessionID: d.SessionID, NativeAnchorID: anchor.AnchorID}
	if err := contracts.Validate("WebBinding", binding); err != nil {
		return Binding{}, errors.New("WEBVIEW_BINDING_CONTRACT_INVALID")
	}
	entry := &boundContext{scope: s, binding: binding, owner: browser, page: page, pageKey: pageKey, documentObject: document, rootObject: root, documentURL: documentURL, localRoots: localRoots, frames: frames, captures: map[string]captured{}}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.scopeClosed(s, d.DeviceID) {
		return Binding{}, errors.New("WEBVIEW_OWNER_CLOSED")
	}
	m.bindings[binding.ContextID] = entry
	return binding, nil
}

func (m *Manager) entry(s Scope, d contracts.Device, id string) (*boundContext, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.bindings[id]
	if entry == nil || m.scopeClosed(s, d.DeviceID) || !sameScope(entry.scope, s) || entry.binding.DeviceID != d.DeviceID || entry.binding.Epoch != d.Epoch || entry.binding.SessionID != d.SessionID {
		return nil, errors.New("WEBVIEW_CONTEXT_STALE_OR_OUT_OF_SCOPE")
	}
	return entry, nil
}

func callParams(entry *boundContext, function string, args []any, byValue bool) map[string]any {
	return map[string]any{"objectId": entry.documentObject, "functionDeclaration": function, "arguments": args, "returnByValue": byValue}
}
func objectArg(id string) map[string]any { return map[string]any{"objectId": id} }
func valueArg(value any) map[string]any  { return map[string]any{"value": value} }

func (m *Manager) Inspect(ctx context.Context, s Scope, d contracts.Device, anchor NativeAnchor, request InspectRequest) (Inspection, error) {
	if err := m.validate(ctx, s, d, anchor, false); err != nil {
		return Inspection{}, err
	}
	if err := validateSelector(request.Selector); err != nil {
		return Inspection{}, err
	}
	entry, err := m.entry(s, d, request.ContextID)
	if err != nil {
		return Inspection{}, err
	}
	entry.owner.mu.Lock()
	defer entry.owner.mu.Unlock()
	entry.mu.Lock()
	defer entry.mu.Unlock()
	owner, err := entry.owner.browser.Verify(ctx)
	if err != nil {
		return Inspection{}, err
	}
	if entry.owner.closed || owner != entry.owner.owner {
		return Inspection{}, errors.New("WEBVIEW_APP_OWNER_CHANGED")
	}
	if err := validateFrameChain(ctx, entry.frames); err != nil {
		return Inspection{}, err
	}
	config := map[string]any{"url": entry.documentURL, "rootPath": entry.localRoots, "selector": request.Selector}
	raw, err := entry.page.Call(ctx, "Runtime.callFunctionOn", callParams(entry, inspectFunction, []any{objectArg(entry.rootObject), valueArg(config)}, false), false)
	if err != nil {
		return Inspection{}, err
	}
	object, err := remoteObject(raw)
	if err != nil {
		return Inspection{}, err
	}
	raw, err = entry.page.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": object, "functionDeclaration": snapshotFunction, "returnByValue": true}, false)
	if err != nil {
		return Inspection{}, err
	}
	var snapshot struct {
		Complete bool      `json:"complete"`
		Total    int       `json:"total"`
		Elements []Element `json:"elements"`
	}
	if err := remoteValue(raw, &snapshot); err != nil || snapshot.Total < 0 || snapshot.Total > 1000000 || len(snapshot.Elements) > MaxElements || snapshot.Complete != (snapshot.Total <= MaxElements) || len(snapshot.Elements) != min(snapshot.Total, MaxElements) {
		return Inspection{}, errors.New("WEBVIEW_INSPECTION_INVALID")
	}
	for index := range snapshot.Elements {
		visible, _, err := projectFramePoint(ctx, entry.frames, snapshot.Elements[index].Bounds)
		if err != nil {
			return Inspection{}, err
		}
		snapshot.Elements[index].Visible = snapshot.Elements[index].Visible && visible
	}
	if err := validateFrameChain(ctx, entry.frames); err != nil {
		return Inspection{}, err
	}
	owner, err = entry.owner.browser.Verify(ctx)
	if err != nil {
		return Inspection{}, err
	}
	if owner != entry.owner.owner {
		return Inspection{}, errors.New("WEBVIEW_APP_OWNER_CHANGED")
	}
	if err := m.validate(ctx, s, d, anchor, false); err != nil {
		return Inspection{}, err
	}
	binding := entry.binding
	binding.NativeAnchorID = anchor.AnchorID
	inspection := Inspection{Binding: binding, CaptureID: store.ID("dom"), Complete: snapshot.Complete, Total: int64(snapshot.Total), Elements: snapshot.Elements}
	for index := range inspection.Elements {
		inspection.Elements[index].NodeID = fmt.Sprintf("%s:%d", inspection.CaptureID, index)
	}
	// Evidence is a versioned snapshot payload. The author response is the
	// canonical WebInspection envelope and acquires its evidenceRef afterward;
	// a snapshot must not contain an impossible self-reference or empty ref.
	payload := evidenceJSON(map[string]any{"version": 1, "binding": inspection.Binding, "captureId": inspection.CaptureID, "complete": inspection.Complete, "total": inspection.Total, "elements": inspection.Elements})
	item, release, err := m.evidence.PutPinned(ctx, s.WorkspaceID, "dom_snapshot", payload)
	if err != nil {
		return Inspection{}, err
	}
	inspection.EvidenceRef = item.EvidenceID
	if err := contracts.Validate("WebInspection", inspection); err != nil {
		release()
		return Inspection{}, errors.New("WEBVIEW_INSPECTION_CONTRACT_INVALID")
	}
	if err := m.db.Put(ctx, "webview_capture", inspection.CaptureID, s.WorkspaceID, inspection); err != nil {
		release()
		return Inspection{}, err
	}
	// Keep the producer pin until owner cleanup. The Orchestrator persists its
	// attempt/check evidence references before closing this owner.
	entry.owner.pins = append(entry.owner.pins, evidencePin{attempt: s.AttemptID, release: release})
	entry.order = append(entry.order, inspection.CaptureID)
	for len(entry.order) > 16 {
		old := entry.order[0]
		entry.order = entry.order[1:]
		value := entry.captures[old]
		delete(entry.captures, old)
		_, _ = entry.page.Call(ctx, "Runtime.releaseObject", map[string]any{"objectId": value.objectID}, false)
	}
	entry.captures[inspection.CaptureID] = captured{inspection: inspection, selector: request.Selector, objectID: object, inputStateHash: anchor.InputStateHash}
	return inspection, nil
}

// Execute neither admits nor settles device state. It returns only the
// matching verified-tool receipt after an admitted single-send protocol call.
func (m *Manager) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand, anchor NativeAnchor) (contracts.Receipt, error) {
	var admitted contracts.NativeInput
	if _, err := m.db.Get(ctx, "input", command.RequestID, &admitted); err != nil {
		return contracts.Receipt{}, err
	}
	receipt := contracts.Receipt{InputID: command.RequestID, PayloadHash: admitted.PayloadHash, Epoch: d.Epoch, SessionID: d.SessionID, Source: "verified_tool_receipt", At: store.Now()}
	reject := func(reason string) (contracts.Receipt, error) {
		receipt.Outcome = "rejected_before_effect"
		receipt.TerminalBasis = reason
		return receipt, nil
	}
	if command.Operation != "web.click" && command.Operation != "web.fill" && command.Operation != "web.scroll" {
		return reject("unsupported web input")
	}
	bytes, err := json.Marshal(command.Params)
	if err != nil {
		return reject("invalid web action")
	}
	var action Action
	if json.Unmarshal(bytes, &action) != nil || validateSelector(action.Selector) != nil || action.App == "" || action.CaptureID == "" || command.Operation == "web.fill" && (action.Text == nil || len(*action.Text) > 10000) {
		return reject("invalid web action")
	}
	m.mu.Lock()
	entry := m.bindings[action.ContextID]
	closing := m.shuttingDown
	if entry != nil {
		closing = m.scopeClosed(entry.scope, d.DeviceID)
	}
	m.mu.Unlock()
	if entry == nil || closing {
		return reject("web context missing")
	}

	if action.App != entry.scope.App || command.SessionID != d.SessionID || d.Epoch != entry.binding.Epoch || d.SessionID != entry.binding.SessionID {
		return reject("web context identity differs")
	}
	if err := m.validate(ctx, entry.scope, d, anchor, true); err != nil {
		return reject(err.Error())
	}
	if _, err := m.db.GetInWorkspace(ctx, "input", command.RequestID, entry.scope.WorkspaceID, &admitted); err != nil || admitted.AttemptID != entry.scope.AttemptID || admitted.OwnerID != entry.scope.OwnerID || admitted.DeviceID != d.DeviceID || admitted.Operation != command.Operation || admitted.CertaintyMode != "verified_tool_receipt" || admitted.StudioState != "dispatching" || d.ActiveInputID != command.RequestID {
		return reject("Authority input admission required")
	}
	entry.owner.mu.Lock()
	defer entry.owner.mu.Unlock()
	entry.mu.Lock()
	defer entry.mu.Unlock()
	capture, ok := entry.captures[action.CaptureID]
	if !ok || !reflect.DeepEqual(capture.selector, action.Selector) || capture.inspection.Binding.NativeAnchorID != anchor.AnchorID || capture.inputStateHash != anchor.InputStateHash {
		return reject("web capture stale or selector changed")
	}
	if !capture.inspection.Complete || len(capture.inspection.Elements) != 1 || capture.inspection.Total != 1 || !capture.inspection.Elements[0].Enabled || command.Operation != "web.scroll" && !capture.inspection.Elements[0].Visible {
		return reject("captured DOM element is not actionable")
	}
	owner, err := entry.owner.browser.Verify(ctx)
	if entry.owner.closed || err != nil || owner != entry.owner.owner {
		return reject("App owner changed before DOM input")
	}
	if err := m.validate(ctx, entry.scope, d, anchor, true); err != nil {
		return reject(err.Error())
	}
	m.mu.Lock()
	closing = m.scopeClosed(entry.scope, d.DeviceID)
	m.mu.Unlock()
	if closing {
		return reject("WebView owner is closing")
	}
	if err := validateFrameChain(ctx, entry.frames); err != nil {
		return reject(err.Error())
	}
	if command.Operation != "web.scroll" {
		visible, uncovered, err := projectFramePoint(ctx, entry.frames, capture.inspection.Elements[0].Bounds)
		if err != nil {
			return reject(err.Error())
		}
		if !visible || !uncovered {
			return reject("frame target covered or outside viewport")
		}
	}
	config := map[string]any{"url": entry.documentURL, "rootPath": entry.localRoots, "selector": action.Selector, "operation": map[string]string{"web.click": "click", "web.fill": "fill", "web.scroll": "scroll"}[command.Operation]}

	if action.Text != nil {
		config["text"] = *action.Text
	}

	// Correctness depends on the live owner, input generation and renderer
	// state, not the duration of debugger reads. This single renderer call
	// compares the retained document/root/node and its full captured state
	// before applying the action. An equal-looking replacement is rejected.
	scrolled := false
	if command.Operation == "web.scroll" && len(entry.frames) > 0 {
		var scrollErr error
		scrolled, scrollErr = scrollFrameChain(ctx, entry.frames)
		if scrollErr != nil {
			if scrolled || WasSent(scrollErr) {
				return receipt, &DispatchError{Sent: true, Code: "WEBVIEW_FRAME_SCROLL_UNCONFIRMED", Cause: scrollErr}
			}
			return reject(scrollErr.Error())
		}
	}
	raw, err := entry.page.Call(ctx, "Runtime.callFunctionOn", callParams(entry, actionFunction, []any{objectArg(entry.rootObject), objectArg(capture.objectID), valueArg(config)}, true), true)
	if err != nil {
		if !WasSent(err) && !scrolled {
			return reject("web protocol rejected before send")
		}
		if scrolled && !WasSent(err) {
			return receipt, &DispatchError{Sent: true, Code: "WEBVIEW_SCROLL_PARTIALLY_COMPLETED", Cause: err}
		}
		return receipt, err
	}
	var result struct{ Phase, Reason string }
	if remoteValue(raw, &result) != nil {
		return receipt, &DispatchError{Sent: true, Code: "WEBVIEW_ACTION_RESULT_UNCONFIRMED"}
	}
	if result.Phase == "rejected" {
		if scrolled {
			return receipt, &DispatchError{Sent: true, Code: "WEBVIEW_SCROLL_PARTIALLY_COMPLETED"}
		}
		return reject("DOM precondition rejected: " + result.Reason)
	}
	if result.Phase != "completed" {
		return receipt, &DispatchError{Sent: true, Code: "WEBVIEW_ACTION_EFFECT_UNCONFIRMED"}
	}
	// A complete protocol reply proves this synchronous DOM call ended. It does
	// not assert navigation, network completion, foreground state, or business
	// correctness. Those are subsequent observations. Rechecking App state with
	// a cancelled caller would discard the original command's known completion.
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	digest := sha256.Sum256(raw)
	proof, release, err := m.evidence.PutPinned(persist, entry.scope.WorkspaceID, "dom_protocol_receipt", evidenceJSON(map[string]any{"inputId": command.RequestID, "contextId": action.ContextID, "captureId": action.CaptureID, "operation": command.Operation, "replyHash": hex.EncodeToString(digest[:]), "phase": result.Phase}))
	if err != nil {
		return receipt, &DispatchError{Sent: true, Code: "WEBVIEW_RECEIPT_DURABILITY_UNAVAILABLE"}
	}
	if err := m.db.Put(persist, "webview_input_receipt", command.RequestID, entry.scope.WorkspaceID, map[string]any{"evidenceId": proof.EvidenceID, "inputId": command.RequestID}); err != nil {
		release()
		return receipt, &DispatchError{Sent: true, Code: "WEBVIEW_RECEIPT_DURABILITY_UNAVAILABLE"}
	}
	entry.owner.pins = append(entry.owner.pins, evidencePin{attempt: entry.scope.AttemptID, release: release})
	receipt.Outcome = "native_settled_ok"
	receipt.At = store.Now()
	receipt.TerminalBasis = "dom-protocol-reply:" + proof.EvidenceID
	return receipt, nil
}

type resourceSink struct {
	manager *Manager
	scope   Scope
	device  contracts.Device
}

func (r *resourceSink) Prepare(ctx context.Context, kind string, metadata map[string]any) (string, error) {
	id := store.ID("web-resource")
	boundMetadata := make(map[string]any, len(metadata)+1)
	for key, value := range metadata {
		boundMetadata[key] = value
	}
	if r.scope.AttemptID != "" {
		boundMetadata["attemptId"] = r.scope.AttemptID
	}
	closure := contracts.ResourceClosure{ResourceID: id, Kind: "webview_" + kind, OwnerScope: r.scope.OwnerScope, OwnerID: r.scope.OwnerID, DeviceID: r.device.DeviceID, Critical: true, RequiredForVerdict: true, Status: "pending", Metadata: boundMetadata}
	err := r.manager.db.Batch(ctx, []store.Doc{{Kind: "closure", ID: id, Workspace: r.scope.WorkspaceID, Value: closure, CreateOnly: true}}, "webview.resource_planned", id, nil)
	return id, err
}
func (r *resourceSink) Closed(ctx context.Context, id, proof string) error {
	var resource contracts.ResourceClosure
	if proof == "" {
		return errors.New("WEBVIEW_CLOSURE_PROOF_REQUIRED")
	}
	if _, err := r.manager.db.GetInWorkspace(ctx, "closure", id, r.scope.WorkspaceID, &resource); err != nil {
		return err
	}
	attempt, hasAttempt := resource.Metadata["attemptId"]
	if resource.OwnerID != r.scope.OwnerID || resource.OwnerScope != r.scope.OwnerScope || resource.DeviceID != r.device.DeviceID || r.scope.AttemptID != "" && attempt != r.scope.AttemptID || r.scope.AttemptID == "" && hasAttempt {
		return errors.New("WEBVIEW_RESOURCE_OWNER_CHANGED")
	}
	resource.Status = "closed"
	resource.ProofRef = proof
	return r.manager.db.Put(ctx, "closure", id, r.scope.WorkspaceID, resource)
}

func (m *Manager) CloseOwner(ctx context.Context, workspace, owner string) ([]contracts.ResourceClosure, error) {
	return m.closeOwner(ctx, workspace, owner, "")
}
func (m *Manager) CloseDeviceOwner(ctx context.Context, workspace, owner, device string) ([]contracts.ResourceClosure, error) {
	if device == "" {
		return nil, errors.New("WEBVIEW_DEVICE_REQUIRED")
	}
	return m.closeOwner(ctx, workspace, owner, device)
}
func (m *Manager) closeOwner(ctx context.Context, workspace, owner, device string) ([]contracts.ResourceClosure, error) {
	key := workspace + "\x00" + owner
	if device != "" {
		key += "\x00" + device
	}
	m.mu.Lock()
	m.closed[key] = true
	pending := []<-chan struct{}{}
	for _, opening := range m.openings {
		if opening.scope.WorkspaceID == workspace && opening.scope.OwnerID == owner && (device == "" || opening.device == device) {
			pending = append(pending, opening.done)
		}
	}
	m.mu.Unlock()
	if err := waitBrowserOpenings(ctx, pending); err != nil {
		return nil, err
	}
	m.mu.Lock()
	browsers := []*browserOwner{}
	for browser := range m.allBrowsers {
		if browser.scope.WorkspaceID == workspace && browser.scope.OwnerID == owner && (device == "" || browser.device.DeviceID == device) {
			browsers = append(browsers, browser)
		}
	}
	m.mu.Unlock()
	var failures []error
	for _, browser := range browsers {
		browser.mu.Lock()
		if err := m.closeBrowser(browser); err != nil {
			failures = append(failures, err)
		} else {
			releasePins(browser, "", true)
			m.forgetClosedBrowser(browser)
		}
		browser.mu.Unlock()
	}
	m.mu.Lock()
	for id, binding := range m.bindings {
		if binding.scope.WorkspaceID == workspace && binding.scope.OwnerID == owner && (device == "" || binding.binding.DeviceID == device) {
			delete(m.bindings, id)
		}
	}
	m.mu.Unlock()
	rows, err := m.db.List(ctx, "closure", workspace)
	if err != nil {
		return nil, err
	}
	out := []contracts.ResourceClosure{}
	for _, row := range rows {
		var closure contracts.ResourceClosure
		if json.Unmarshal(row, &closure) != nil {
			return nil, errors.New("WEBVIEW_CLOSURE_INVALID")
		}
		if closure.OwnerID == owner && (device == "" || closure.DeviceID == device) && len(closure.Kind) > 8 && closure.Kind[:8] == "webview_" {
			out = append(out, closure)
			if closure.Status != "closed" {
				failures = append(failures, errors.New("WEBVIEW_RESOURCE_CLOSURE_UNCONFIRMED"))
			}
		}
	}
	return out, errors.Join(failures...)
}

func evidenceJSON(value any) []byte { raw, _ := json.Marshal(value); return raw }
func (m *Manager) EvidenceForInput(ctx context.Context, workspace, id string) (string, error) {
	var record struct {
		EvidenceID string `json:"evidenceId"`
	}
	_, err := m.db.GetInWorkspace(ctx, "webview_input_receipt", id, workspace, &record)
	return record.EvidenceID, err
}

// Close drains only this Engine's registered owners. It neither closes the DB
// nor treats process exit as evidence that a remote forwarding rule vanished.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.shuttingDown = true
	owners := map[string]struct{ workspace, owner, device string }{}
	for _, known := range m.known {
		key := known.scope.WorkspaceID + "\x00" + known.scope.OwnerID + "\x00" + known.device.DeviceID
		owners[key] = struct{ workspace, owner, device string }{known.scope.WorkspaceID, known.scope.OwnerID, known.device.DeviceID}
	}
	m.mu.Unlock()
	keys := make([]string, 0, len(owners))
	for key := range owners {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var failures []error
	for _, key := range keys {
		owner := owners[key]
		if _, err := m.CloseDeviceOwner(ctx, owner.workspace, owner.owner, owner.device); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
