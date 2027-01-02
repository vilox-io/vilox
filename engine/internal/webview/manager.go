package webview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/digest"
	"github.com/vilox-io/vilox/engine/internal/evidence"
	"github.com/vilox-io/vilox/engine/internal/store"
)

type browserOwner struct {
	scope    Scope
	device   contracts.Device
	browser  Browser
	closed   bool
	closeMu  sync.Mutex
	pages    map[string]*pageOwner
	closeErr error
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
	captures                   map[string]captured
	order                      []string
}
type Manager struct {
	evidence *evidence.Store
	adapters map[string]Adapter
	mu       sync.Mutex
	calls    map[string]*browserCalls
	browsers map[string]*browserOwner
	bindings map[string]*boundContext
	// Close markers block new producers while a close is in flight and stay
	// only when a close failed; successful closes remove them.
	closed         map[string]bool
	closedAttempts map[string]bool
	shuttingDown   bool
}

func New(ev *evidence.Store, adapters map[string]Adapter) *Manager {
	return &Manager{
		evidence: ev, adapters: adapters, calls: make(map[string]*browserCalls),
		browsers: make(map[string]*browserOwner), bindings: make(map[string]*boundContext),
		closed: make(map[string]bool), closedAttempts: make(map[string]bool),
	}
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

// Caller holds m.mu. No remote operation or owner wait occurs under m.mu.
func (m *Manager) scopeClosed(s Scope, device string) bool {
	return m.shuttingDown || m.closed[ownerKey(s)+"\x00"+device] || s.AttemptID != "" && m.closedAttempts[attemptKey(s.WorkspaceID, s.AttemptID)]
}

func (m *Manager) validate(s Scope, d contracts.Device, anchor NativeAnchor) error {
	if m.evidence == nil || s.WorkspaceID == "" || s.HoldID == "" || s.OwnerID == "" || s.App == "" || d.DeviceID == "" {
		return errors.New("WEBVIEW_ENGINE_SCOPE_REQUIRED")
	}
	m.mu.Lock()
	closed := m.scopeClosed(s, d.DeviceID)
	m.mu.Unlock()
	if closed {
		return errors.New("WEBVIEW_OWNER_OR_ATTEMPT_CLOSED")
	}
	if anchor.AnchorID == "" || anchor.WorkspaceID != s.WorkspaceID || anchor.HoldID != s.HoldID || anchor.OwnerID != s.OwnerID || anchor.DeviceID != d.DeviceID || anchor.AppContext != s.App {
		return errors.New("WEBVIEW_NATIVE_ANCHOR_REQUIRED")
	}
	return nil
}
func (m *Manager) browser(ctx context.Context, s Scope, d contracts.Device, freshBind bool) (*browserOwner, error) {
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
		unchanged := !value.closed &&
			value.device.PlatformIdentityRef == d.PlatformIdentityRef &&
			value.device.Epoch == d.Epoch && value.device.SessionID == d.SessionID &&
			value.scope.DebugPort == s.DebugPort
		if unchanged {
			return value, nil
		}
		err := m.closeBrowser(ctx, value)
		if err == nil {
			m.forgetClosedBrowser(value)
		}
		if err != nil {
			return nil, err
		}
		// An explicit new bind after a fresh native anchor may establish a
		// restarted App. Existing contexts keep their old, now closed owner.
	}
	if adapter == nil {
		return nil, errors.New("WEBVIEW_PLATFORM_UNAVAILABLE")
	}
	browser, err := adapter.Open(ctx, d, s.App, Options{DebugPort: s.DebugPort})
	if err != nil {
		return nil, err
	}
	value = &browserOwner{scope: s, device: d, browser: browser, pages: map[string]*pageOwner{}}
	m.mu.Lock()
	m.browsers[key] = value
	m.mu.Unlock()
	return value, nil
}
func (m *Manager) Targets(ctx context.Context, s Scope, d contracts.Device, anchor NativeAnchor) ([]Target, error) {
	if err := m.validate(s, d, anchor); err != nil {
		return nil, err
	}
	leave, err := m.beginBrowserCall(ctx, s, d)
	if err != nil {
		return nil, err
	}
	defer leave()
	browser, err := m.browser(ctx, s, d, false)
	if err != nil {
		if errors.Is(err, ErrNoTargets) {
			return []Target{}, m.validate(s, d, anchor)
		}
		return nil, err
	}
	if browser.closed {
		return nil, errors.New("WEBVIEW_OWNER_CLOSED")
	}
	inventory, err := browser.browser.Targets(ctx)
	if err != nil {
		return nil, err
	}
	for _, target := range inventory.Targets {
		if target.App != s.App || contracts.Validate("WebTarget", target) != nil {
			return nil, errors.New("WEBVIEW_CROSS_APP_TARGET_REJECTED")
		}
	}
	if err := m.validate(s, d, anchor); err != nil {
		return nil, err
	}
	return inventory.Targets, nil
}

func (m *Manager) Bind(ctx context.Context, s Scope, d contracts.Device, anchor NativeAnchor, request BindRequest) (Binding, error) {
	return m.bind(ctx, s, d, anchor, request, false)
}

// BindCurrent observes the page selected by target ID. The discovery listing
// can lag same-document navigation, so read the address from the captured
// document. Authored bindings continue to require their exact expected URL.
func (m *Manager) BindCurrent(ctx context.Context, s Scope, d contracts.Device, anchor NativeAnchor, request BindRequest) (Binding, error) {
	if request.TargetID == "" || request.ParentContextID != "" {
		return Binding{}, errors.New("WEBVIEW_BINDING_INVALID")
	}
	return m.bind(ctx, s, d, anchor, request, true)
}

func (m *Manager) bind(ctx context.Context, s Scope, d contracts.Device, anchor NativeAnchor, request BindRequest, readCurrentURL bool) (Binding, error) {
	if request.DebugPort != 0 {
		if request.DebugPort < 1025 || request.DebugPort > 65535 || s.DebugPort != 0 && s.DebugPort != int(request.DebugPort) {
			return Binding{}, errors.New("WEBVIEW_DEBUG_PORT_CONFLICT")
		}
		s.DebugPort = int(request.DebugPort)
	}
	if err := m.validate(s, d, anchor); err != nil {
		return Binding{}, err
	}
	if request.URL == "" || len(request.URL) > 16384 || validateRoots(request.RootPath) != nil {
		return Binding{}, errors.New("WEBVIEW_BINDING_INVALID")
	}
	request.RootPath = append([]Root{}, request.RootPath...)
	leave, err := m.beginBrowserCall(ctx, s, d)
	if err != nil {
		return Binding{}, err
	}
	defer leave()
	browser, err := m.browser(ctx, s, d, request.ParentContextID == "")
	if err != nil {
		return Binding{}, err
	}
	if err := m.validate(s, d, anchor); err != nil {
		return Binding{}, err
	}
	if browser.closed {
		return Binding{}, errors.New("WEBVIEW_BROWSER_CLOSED")
	}
	var page Page
	var document, documentID, targetID, pageKey string
	documentURL := request.URL
	localRoots := []Root{}
	frames := []frameBoundary{}
	roots := request.RootPath
	if request.ParentContextID != "" {
		parent, err := m.entry(s, d, request.ParentContextID)
		if err != nil || parent.binding.URL != request.URL || request.TargetID != "" && request.TargetID != parent.binding.TargetID {
			return Binding{}, errors.New("WEBVIEW_PARENT_CONTEXT_INVALID")
		}
		if len(request.RootPath) <= len(parent.binding.RootPath) || !reflect.DeepEqual(request.RootPath[:len(parent.binding.RootPath)], parent.binding.RootPath) {
			return Binding{}, errors.New("WEBVIEW_PARENT_ROOT_PATH_INVALID")
		}
		page, document, documentID, targetID, pageKey = parent.page, parent.documentObject, parent.binding.DocumentID, parent.binding.TargetID, parent.pageKey
		documentURL, localRoots, frames = parent.documentURL, append([]Root{}, parent.localRoots...), append([]frameBoundary{}, parent.frames...)
		roots = request.RootPath[len(parent.binding.RootPath):]
	} else {
		inventory, err := browser.browser.Targets(ctx)
		if err != nil {
			return Binding{}, err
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
		if page != nil && request.ParentContextID == "" {
			// A fresh top-level bind supersedes the older bindings sharing this
			// debugger connection: their document/root objects are replaced by
			// the new document below and must not accept later input.
			m.dropBindings(ctx, browser, pageKey)
		}
		if page == nil {
			// The inventory supplies the private protocol descriptor for this
			// attachment and document/root resolution.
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
		if readCurrentURL {
			location, err := page.Call(ctx, "Runtime.callFunctionOn", map[string]any{
				"objectId": document, "functionDeclaration": "function(){return this.location.href}",
				"returnByValue": true,
			}, false)
			if err != nil {
				return Binding{}, err
			}
			if err := remoteValue(location, &documentURL); err != nil || documentURL == "" || len(documentURL) > 16384 {
				return Binding{}, errors.New("WEBVIEW_DOCUMENT_UNAVAILABLE")
			}
			request.URL = documentURL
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
	if err := m.validate(s, d, anchor); err != nil {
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
	if entry == nil || m.scopeClosed(s, d.DeviceID) || !sameScope(entry.scope, s) || entry.binding.DeviceID != d.DeviceID {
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
	if err := m.validate(s, d, anchor); err != nil {
		return Inspection{}, err
	}
	leave, err := m.beginBrowserCall(ctx, s, d)
	if err != nil {
		return Inspection{}, err
	}
	defer leave()
	return m.inspect(ctx, ctx, s, d, anchor, request, true)
}

// CheckSnapshot never publishes a capture. A short assertion deadline
// ends the wait, but closing a shared CDP/WebKit connection would destroy
// the author's explicit handles. Keep ownership until the admitted read
// drains under the attempt and the transport's own hard deadline.
func (m *Manager) CheckSnapshot(ctx, execution context.Context, s Scope, d contracts.Device, request InspectRequest, current func() (NativeAnchor, error)) (Inspection, error) {
	leave, err := m.beginBrowserCall(ctx, s, d)
	if err != nil {
		return Inspection{}, err
	}
	anchor, err := current()
	if err == nil {
		err = m.validate(s, d, anchor)
	}
	if err != nil {
		leave()
		return Inspection{}, err
	}
	wire, cancel := context.WithCancel(execution)
	done := make(chan struct{})
	var data Inspection
	go func() {
		defer close(done)
		defer cancel()
		defer leave()
		data, err = m.inspect(ctx, wire, s, d, anchor, request, false)
	}()
	select {
	case <-done:
		return data, err
	case <-ctx.Done():
		if context.Cause(ctx) != ErrCheckBudget {
			cancel()
		}
		return Inspection{}, ctx.Err()
	}
}

var ErrCheckBudget = errors.New("DOM assertion deadline")

func (m *Manager) inspect(ctx, wire context.Context, s Scope, d contracts.Device, anchor NativeAnchor, request InspectRequest, retain bool) (inspection Inspection, err error) {
	if err := validateSelector(request.Selector); err != nil {
		return Inspection{}, err
	}
	entry, err := m.entry(s, d, request.ContextID)
	if err != nil {
		return Inspection{}, err
	}
	if entry.owner.closed {
		return Inspection{}, errors.New("WEBVIEW_OWNER_CLOSED")
	}
	if entry.captures == nil {
		return Inspection{}, errors.New("WEBVIEW_CONTEXT_STALE_OR_OUT_OF_SCOPE")
	}
	config := map[string]any{"url": entry.documentURL, "rootPath": entry.localRoots, "selector": request.Selector, "snapshotOnly": !retain}
	if err := ctx.Err(); err != nil {
		return Inspection{}, err
	}
	raw, err := entry.page.Call(wire, "Runtime.callFunctionOn", callParams(entry, inspectFunction, []any{objectArg(entry.rootObject), valueArg(config)}, !retain), false)
	if err != nil {
		return Inspection{}, err
	}
	if !retain && ctx.Err() != nil {
		return Inspection{}, ctx.Err()
	}
	var object string
	if retain {
		object, err = remoteObject(raw)
		if err != nil {
			return Inspection{}, err
		}
		defer func() {
			if err != nil {
				entry.releaseObject(ctx, object)
			}
		}()
		raw, err = entry.page.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": object, "functionDeclaration": snapshotFunction, "returnByValue": true}, false)
		if err != nil {
			return Inspection{}, err
		}
	}
	var snapshot struct {
		Complete bool      `json:"complete"`
		Total    int       `json:"total"`
		Elements []Element `json:"elements"`
	}
	if err := remoteValue(raw, &snapshot); err != nil {
		if !retain && errs.HasCode(err, "WEBVIEW_RESULT_UNAVAILABLE") {
			return Inspection{}, errors.New("WEBVIEW_DOCUMENT_UNAVAILABLE")
		}
		return Inspection{}, errors.New("WEBVIEW_INSPECTION_INVALID")
	}
	if snapshot.Total < 0 || snapshot.Total > 1000000 || len(snapshot.Elements) > MaxElements || snapshot.Complete != (snapshot.Total <= MaxElements) || len(snapshot.Elements) != min(snapshot.Total, MaxElements) {
		return Inspection{}, errors.New("WEBVIEW_INSPECTION_INVALID")
	}
	// Even an empty child document cannot prove absence if its parent
	// frame was replaced while the binding was open.
	if !retain && len(snapshot.Elements) == 0 {
		for _, frame := range entry.frames {
			if err := ctx.Err(); err != nil {
				return Inspection{}, err
			}
			raw, err := frameCall(wire, frame, frameCurrentFunction, nil, false)
			if err != nil {
				return Inspection{}, err
			}
			var current bool
			if remoteValue(raw, &current) != nil || !current {
				return Inspection{}, errors.New("WEBVIEW_FRAME_DOM_UNAVAILABLE")
			}
		}
	}
	for index := range snapshot.Elements {
		element := &snapshot.Elements[index]
		// The debugger response crosses a process boundary. Never retain
		// protected content in the capture cache, evidence, or Worker reply.
		if element.Protected {
			element.Value, element.ValueAvailable = nil, false
			element.Text, element.TextComplete = "", false
		}
		visible, _, err := projectFramePoint(ctx, wire, entry.frames, element.Bounds)
		if err != nil {
			return Inspection{}, err
		}
		element.Visible = element.Visible && visible
	}
	if err := m.validate(s, d, anchor); err != nil {
		return Inspection{}, err
	}
	binding := entry.binding
	binding.NativeAnchorID = anchor.AnchorID
	inspection = Inspection{Binding: binding, CaptureID: store.ID("dom"), Complete: snapshot.Complete, Total: int64(snapshot.Total), Elements: snapshot.Elements}
	for index := range inspection.Elements {
		inspection.Elements[index].NodeID = fmt.Sprintf("%s:%d", inspection.CaptureID, index)
	}
	if !retain {
		// Validate the entire array in one pass. A transient read has no
		// evidenceRef, so it cannot be validated as a published inspection.
		if contracts.Validate("WebInspection/properties/elements", inspection.Elements) != nil || contracts.Validate("WebBinding", binding) != nil {
			return Inspection{}, errors.New("WEBVIEW_INSPECTION_CONTRACT_INVALID")
		}
		return inspection, nil
	}
	// Evidence is a versioned snapshot payload. The author response is the
	// canonical WebInspection envelope and acquires its evidenceRef afterward;
	// a snapshot must not contain an impossible self-reference or empty ref.
	payload := evidenceJSON(map[string]any{"version": 1, "binding": inspection.Binding, "captureId": inspection.CaptureID, "complete": inspection.Complete, "total": inspection.Total, "elements": inspection.Elements})
	item, err := m.evidence.Put(ctx, s.WorkspaceID, "dom_snapshot", payload)
	if err != nil {
		return Inspection{}, err
	}
	inspection.EvidenceRef = item.EvidenceID
	if err := contracts.Validate("WebInspection", inspection); err != nil {
		m.evidence.Delete(item.EvidenceID)
		return Inspection{}, errors.New("WEBVIEW_INSPECTION_CONTRACT_INVALID")
	}
	entry.order = append(entry.order, inspection.CaptureID)
	for len(entry.order) > 16 {
		old := entry.order[0]
		entry.order = entry.order[1:]
		value := entry.captures[old]
		delete(entry.captures, old)
		m.evidence.Delete(value.inspection.EvidenceRef)
		entry.releaseObject(ctx, value.objectID)
	}
	entry.captures[inspection.CaptureID] = captured{inspection: inspection, selector: request.Selector, objectID: object, inputStateHash: anchor.InputStateHash}
	return inspection, nil
}

// Execute reports whether a mutating protocol call was sent independently
// of its outcome. A renderer can reject a sent call before its first effect.
func (m *Manager) Execute(ctx context.Context, d contracts.Device, command contracts.NativeCommand, anchor NativeAnchor) (contracts.Receipt, bool, error) {
	payload, err := json.Marshal(command.Params)
	if err != nil {
		return contracts.Receipt{}, false, err
	}
	receipt := contracts.Receipt{InputID: command.RequestID, PayloadHash: digest.Hash(payload), Epoch: d.Epoch, SessionID: d.SessionID, Source: "verified_tool_receipt", At: store.Now()}
	sent := false
	reject := func(reason string) (contracts.Receipt, bool, error) {
		receipt.Outcome = "rejected_before_effect"
		receipt.TerminalBasis = reason
		return receipt, sent, nil
	}
	if command.Operation != "web.click" && command.Operation != "web.fill" && command.Operation != "web.scroll" {
		return reject("unsupported web input")
	}
	var action Action
	if json.Unmarshal(payload, &action) != nil || validateSelector(action.Selector) != nil || action.App == "" || action.CaptureID == "" || command.Operation == "web.fill" && (action.Text == nil || len(*action.Text) > 10000) {
		return reject("invalid web action")
	}
	m.mu.Lock()
	entry := m.bindings[action.ContextID]
	m.mu.Unlock()
	if entry == nil {
		return reject("web context missing")
	}

	leave, err := m.beginBrowserCall(ctx, entry.scope, d)
	if err != nil {
		return reject("web context missing")
	}
	defer leave()
	// A top-level bind may have replaced this page while we waited.
	current, err := m.entry(entry.scope, d, action.ContextID)
	if err != nil || current != entry || entry.owner.closed {
		return reject("web context missing")
	}
	if action.App != entry.scope.App || entry.binding.Epoch != d.Epoch || entry.binding.SessionID != d.SessionID ||
		anchor.Epoch != d.Epoch || anchor.SessionID != d.SessionID || command.SessionID != d.SessionID {
		return reject("web context identity differs")
	}
	if err := m.validate(entry.scope, d, anchor); err != nil {
		return reject(err.Error())
	}
	capture, ok := entry.captures[action.CaptureID]
	if !ok || !reflect.DeepEqual(capture.selector, action.Selector) || capture.inspection.Binding.NativeAnchorID != anchor.AnchorID || capture.inputStateHash != anchor.InputStateHash {
		return reject("web capture stale or selector changed")
	}
	if !capture.inspection.Complete || len(capture.inspection.Elements) != 1 || capture.inspection.Total != 1 || !capture.inspection.Elements[0].Enabled || command.Operation != "web.scroll" && !capture.inspection.Elements[0].Visible {
		return reject("captured DOM element is not actionable")
	}
	config := map[string]any{"url": entry.documentURL, "rootPath": entry.localRoots, "selector": action.Selector, "operation": map[string]string{"web.click": "click", "web.fill": "fill", "web.scroll": "scroll"}[command.Operation]}

	if action.Text != nil {
		config["text"] = *action.Text
	}

	args := []any{objectArg(entry.rootObject), objectArg(capture.objectID), valueArg(config)}
	// Frames need a live point in their parent documents, or a target check
	// before scrolling any host. The final renderer call checks identity again.
	if len(entry.frames) > 0 {
		raw, err := entry.page.Call(ctx, "Runtime.callFunctionOn", callParams(entry, frameTargetFunction, args, true), false)
		var box Box
		if err != nil || remoteValue(raw, &box) != nil {
			return reject("web capture stale or selector changed")
		}
		if command.Operation == "web.scroll" {
			receipt.Partial, sent, err = scrollFrameChain(ctx, entry.frames)
			if err != nil {
				if receipt.Partial || WasSent(err) {
					receipt.Outcome = "unknown"
					return receipt, sent, &DispatchError{Sent: true, Code: "WEBVIEW_FRAME_SCROLL_RESULT_UNAVAILABLE", Cause: err}
				}
				return reject(err.Error())
			}
		} else {
			visible, uncovered, err := projectFramePoint(ctx, ctx, entry.frames, box)
			if err != nil {
				return reject(err.Error())
			}
			if !visible || !uncovered {
				return reject("frame target covered or outside viewport")
			}
		}
	}
	receipt.Outcome = "unknown"
	raw, err := entry.page.Call(ctx, "Runtime.callFunctionOn", callParams(entry, actionFunction, args, true), true)
	if err != nil {
		if WasSent(err) {
			return receipt, true, err
		}
		if receipt.Partial {
			return receipt, true, &DispatchError{Sent: true, Code: "WEBVIEW_SCROLL_PARTIALLY_COMPLETED", Cause: err}
		}
		return reject("web protocol rejected before send")
	}
	sent = true
	var result struct{ Phase, Reason string }
	if remoteValue(raw, &result) != nil {
		return receipt, true, &DispatchError{Sent: true, Code: "WEBVIEW_ACTION_RESULT_UNAVAILABLE"}
	}
	if result.Phase == "rejected" {
		if receipt.Partial {
			return receipt, true, &DispatchError{Sent: true, Code: "WEBVIEW_SCROLL_PARTIALLY_COMPLETED"}
		}
		return reject("DOM precondition rejected: " + result.Reason)
	}
	if result.Phase == "unknown" {
		return receipt, true, &DispatchError{Sent: true, Code: "WEB_INPUT_OUTCOME_UNKNOWN"}
	}
	if result.Phase != "completed" {
		return receipt, true, &DispatchError{Sent: true, Code: "WEBVIEW_ACTION_RESULT_INVALID"}
	}
	// A complete protocol reply proves this synchronous DOM call ended. It does
	// not assert navigation, network completion, foreground state, or business
	// correctness. Those are subsequent observations.
	receipt.Outcome = "native_settled_ok"
	receipt.Partial = false
	receipt.At = store.Now()
	receipt.TerminalBasis = "dom-protocol-reply"
	return receipt, true, nil
}

func (m *Manager) CloseDeviceOwner(ctx context.Context, workspace, owner, device string) error {
	if device == "" {
		return errors.New("WEBVIEW_DEVICE_REQUIRED")
	}
	key := workspace + "\x00" + owner + "\x00" + device
	return m.closeMatching(ctx, m.closed, key, func(scope Scope, id string) bool {
		return scope.WorkspaceID == workspace && scope.OwnerID == owner && id == device
	})
}

func evidenceJSON(value any) []byte { raw, _ := json.Marshal(value); return raw }

// Close drains only this Engine's registered owners. It neither closes the DB
// nor treats process exit as evidence that a remote forwarding rule vanished.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.shuttingDown = true
	owners := map[string]struct{ workspace, owner, device string }{}
	for _, browser := range m.browsers {
		key := browser.scope.WorkspaceID + "\x00" + browser.scope.OwnerID + "\x00" + browser.device.DeviceID
		owners[key] = struct{ workspace, owner, device string }{browser.scope.WorkspaceID, browser.scope.OwnerID, browser.device.DeviceID}
	}
	for _, call := range m.calls {
		key := call.scope.WorkspaceID + "\x00" + call.scope.OwnerID + "\x00" + call.device
		owners[key] = struct{ workspace, owner, device string }{call.scope.WorkspaceID, call.scope.OwnerID, call.device}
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
		if err := m.CloseDeviceOwner(ctx, owner.workspace, owner.owner, owner.device); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
