package webview

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/internal/executiontrace"
	"github.com/vilox-io/vilox/engine/internal/store"
	"howett.net/plist"
)

// WebKit Inspector wire protocol references:
// github.com/danielpaulus/go-ios @ v1.3.2 ios/webinspector/webinspector.go
// WebKit/Source/JavaScriptCore/inspector/protocol/Runtime.json
// Only plist transport and these narrow protocol messages are used. There is
// no automation launch, Safari fallback, library Evaluate, or input retry.
type inspectorApp struct {
	ID, Bundle, PID string
	Active          bool
}
type inspectorPage struct {
	ID              int
	Key, URL, Title string
}
type inspectorWire struct {
	conn        io.ReadWriteCloser
	write       sync.Mutex
	mu          sync.Mutex
	apps        map[string]inspectorApp
	appsListed  bool
	pages       map[string]map[string]inspectorPage
	listing     map[string]uint64
	changed     chan struct{}
	messages    chan json.RawMessage
	closed      bool
	closeMu     sync.Mutex
	closeErr    error
	failure     error
	identifier  string
	selectedApp string
	trace       bool
}

func openInspectorWire(ctx context.Context, app string, dial func(context.Context) (io.ReadWriteCloser, error)) (*inspectorWire, error) {
	ctx, cancel := context.WithDeadline(ctx, protocolDeadline(ctx))
	defer cancel()
	conn, err := dial(ctx)
	if err != nil {
		slog.Warn("WebKit inspector transport unavailable", "app", app, "cause", err)
		return nil, errors.New("IOS_WEBINSPECTOR_TRANSPORT_UNAVAILABLE")
	}
	w := &inspectorWire{conn: conn, apps: map[string]inspectorApp{}, pages: map[string]map[string]inspectorPage{}, listing: map[string]uint64{}, changed: make(chan struct{}), messages: make(chan json.RawMessage, 256), identifier: strings.ToUpper(store.ID("inspector"))}
	w.trace = executiontrace.TraceID(ctx) != ""
	stop := context.AfterFunc(ctx, func() { _ = w.close() })
	defer stop()
	go w.readLoop()
	if err := w.send("_rpc_reportIdentifier:", nil); err != nil {
		return nil, joinCloseError(err, w.close())
	}
	if err := w.send("_rpc_getConnectedApplications:", map[string]any{}); err != nil {
		return nil, joinCloseError(err, w.close())
	}
	return w, nil
}

func joinCloseError(err, closeErr error) error {
	if closeErr == nil {
		return err
	}
	if err == nil {
		return closeErr
	}
	return errors.Join(err, closeErr)
}

func (w *inspectorWire) send(selector string, args map[string]any) error {
	w.write.Lock()
	defer w.write.Unlock()
	w.mu.Lock()
	closed := w.closed
	w.mu.Unlock()
	if closed {
		return errors.New("WEBKIT_INSPECTOR_CLOSED")
	}
	argument := map[string]any{"WIRConnectionIdentifierKey": w.identifier}
	for k, v := range args {
		argument[k] = v
	}
	body, err := plist.Marshal(map[string]any{"__selector": selector, "__argument": argument}, plist.XMLFormat)
	if err != nil {
		return err
	}
	if len(body) > maxProtocolBytes {
		return errors.New("WEBKIT_MESSAGE_BUDGET")
	}
	frame := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(body)))
	copy(frame[4:], body)
	if w.trace {
		slog.Info("WebKit frame send", "wire", w.identifier, "selector", selector, "bytes", len(frame), "app", args["WIRApplicationIdentifierKey"], "page", args["WIRPageIdentifierKey"], "sender", args["WIRSenderKey"])
	}
	for len(frame) > 0 {
		n, err := w.conn.Write(frame)
		if err != nil {
			return w.writeFailure(selector, "frame", err)
		}
		if n <= 0 {
			return w.writeFailure(selector, "frame", io.ErrShortWrite)
		}
		frame = frame[n:]
	}
	// The paired device service requires an empty service message to flush a
	// completed frame. Simulator sockets have no such transport requirement.
	if flusher, ok := w.conn.(interface{ FlushMessage() error }); ok {
		if err := flusher.FlushMessage(); err != nil {
			return w.writeFailure(selector, "flush", err)
		}
	}
	return nil
}

func (w *inspectorWire) writeFailure(selector, phase string, cause error) error {
	slog.Warn("WebKit inspector write failed", "wire", w.identifier, "selector", selector, "phase", phase, "error", cause)
	return &DispatchError{Code: "WEBKIT_WRITE_FAILED", Cause: cause}
}

func (w *inspectorWire) notify() { close(w.changed); w.changed = make(chan struct{}) }
func (w *inspectorWire) readLoop() {
	for {
		var length [4]byte
		n, err := io.ReadFull(w.conn, length[:])
		if w.trace {
			slog.Info("WebKit frame header received", "wire", w.identifier, "bytes", n, "error", err)
		}
		if err != nil {
			w.fail(&DispatchError{Code: "WEBKIT_READ_ENDED", Cause: err})
			return
		}
		size := binary.BigEndian.Uint32(length[:])
		if size == 0 || size > maxProtocolBytes {
			w.fail(errors.New("WEBKIT_MESSAGE_BUDGET"))
			return
		}
		body := make([]byte, size)
		n, err = io.ReadFull(w.conn, body)
		if w.trace {
			slog.Info("WebKit frame body received", "wire", w.identifier, "expectedBytes", size, "bytes", n, "error", err)
		}
		if err != nil {
			w.fail(&DispatchError{Code: "WEBKIT_MESSAGE_INCOMPLETE", Cause: err})
			return
		}
		var message map[string]any
		if _, err := plist.Unmarshal(body, &message); err != nil {
			w.fail(errors.New("WEBKIT_MESSAGE_INVALID"))
			return
		}
		if err := w.receive(message); err != nil {
			slog.Warn("WebKit inspector message rejected", "selector", text(message["__selector"]), "cause", err)
			w.fail(err)
			return
		}
	}
}
func (w *inspectorWire) fail(err error) {
	w.mu.Lock()
	if w.failure == nil {
		w.failure = err
	}
	w.notify()
	w.mu.Unlock()
	_ = w.close()
}
func dict(value any) (map[string]any, bool) { v, ok := value.(map[string]any); return v, ok }
func text(value any) string                 { v, _ := value.(string); return v }
func number(value any) (int, bool) {
	switch v := value.(type) {
	case uint64:
		if v > 1<<31-1 {
			return 0, false
		}
		return int(v), true
	case int64:
		if v < 0 || v > 1<<31-1 {
			return 0, false
		}
		return int(v), true
	case float64:
		if v < 0 || v > 1<<31-1 || float64(int(v)) != v {
			return 0, false
		}
		return int(v), true
	case json.Number:
		n, err := strconv.Atoi(v.String())
		return n, err == nil
	case int:
		return v, v >= 0
	}
	return 0, false
}

// The supported relay profile has bool or integer activity states: 0 is
// inactive and 1/2 are active. iOS 27 sends plist integer 2; go-ios v1.3.2 and
// Appium remote-debugger v17.5.8 treat zero as inactive. This is a wire profile,
// not an Apple-published enum. Unknown values never grant activity, and the
// adapter still confirms the App is foreground and matches the relay PID.
func inspectorApplicationActive(value any) (bool, bool) {
	switch state := value.(type) {
	case bool:
		return state, true
	case uint64:
		if state <= 2 {
			return state != 0, true
		}
	case int64:
		if state >= 0 && state <= 2 {
			return state != 0, true
		}
	}
	return false, false
}

func (w *inspectorWire) receive(message map[string]any) error {
	selector := text(message["__selector"])
	argument, ok := dict(message["__argument"])
	if !ok {
		return errors.New("WEBKIT_ARGUMENT_INVALID")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	parseApp := func(id string, raw any) (inspectorApp, error) {
		value, ok := dict(raw)
		if !ok {
			return inspectorApp{}, errors.New("WEBKIT_APP_INVALID")
		}
		if advertised := text(value["WIRApplicationIdentifierKey"]); advertised != "" && advertised != id {
			return inspectorApp{}, errors.New("WEBKIT_APP_ID_DIFFERS")
		}
		if !strings.HasPrefix(id, "PID:") {
			return inspectorApp{}, errors.New("WEBKIT_APP_PID_REQUIRED")
		}
		pid := strings.TrimPrefix(id, "PID:")
		if n, err := strconv.ParseUint(pid, 10, 32); err != nil || n == 0 {
			return inspectorApp{}, errors.New("WEBKIT_APP_PID_INVALID")
		}
		active, ok := inspectorApplicationActive(value["WIRIsApplicationActiveKey"])
		if !ok {
			return inspectorApp{}, errors.New("WEBKIT_APP_ACTIVE_STATE_REQUIRED")
		}
		return inspectorApp{ID: id, PID: pid, Bundle: text(value["WIRApplicationBundleIdentifierKey"]), Active: active}, nil
	}
	switch selector {
	case "_rpc_reportConnectedApplicationList:":
		entries, ok := dict(argument["WIRApplicationDictionaryKey"])
		if !ok {
			return errors.New("WEBKIT_APP_INVENTORY_INVALID")
		}
		for id, raw := range entries {
			if !strings.HasPrefix(id, "PID:") {
				continue
			}
			app, err := parseApp(id, raw)
			if err != nil {
				return err
			}
			w.apps[id] = app
		}
		for id := range w.apps {
			if _, found := entries[id]; !found {
				app := w.apps[id]
				app.Active = false
				w.apps[id] = app
				delete(w.pages, id)
			}
		}
		w.appsListed = true
		w.notify()
	case "_rpc_applicationConnected:", "_rpc_applicationUpdated:":
		id := text(argument["WIRApplicationIdentifierKey"])
		if !strings.HasPrefix(id, "PID:") {
			return nil
		}
		app, err := parseApp(id, argument)
		if err != nil {
			return err
		}
		w.apps[id] = app
		w.notify()
	case "_rpc_applicationDisconnected:":
		id := text(argument["WIRApplicationIdentifierKey"])
		app, found := w.apps[id]
		if found {
			app.Active = false
			w.apps[id] = app
		}
		delete(w.pages, id)
		w.notify()
	case "_rpc_applicationSentListing:":
		id := text(argument["WIRApplicationIdentifierKey"])
		if _, found := w.apps[id]; !found {
			return errors.New("WEBKIT_LISTING_APP_UNKNOWN")
		}
		listing, ok := dict(argument["WIRListingKey"])
		if !ok || len(listing) > 128 {
			return errors.New("WEBKIT_PAGE_INVENTORY_INVALID")
		}
		pages := map[string]inspectorPage{}
		for key, raw := range listing {
			value, ok := dict(raw)
			if !ok {
				return errors.New("WEBKIT_PAGE_INVALID")
			}
			kind := text(value["WIRTypeKey"])
			if kind != "WIRTypeWeb" && kind != "WIRTypeWebPage" {
				continue
			}
			identifier, ok := number(value["WIRPageIdentifierKey"])
			if !ok {
				return errors.New("WEBKIT_PAGE_ID_INVALID")
			}
			pages[key] = inspectorPage{ID: identifier, Key: key, URL: text(value["WIRURLKey"]), Title: text(value["WIRTitleKey"])}
		}
		w.pages[id] = pages
		w.listing[id]++
		w.notify()
	case "_rpc_applicationSentData:":
		if id := text(argument["WIRApplicationIdentifierKey"]); id != "" && w.selectedApp != "" && id != w.selectedApp {
			return errors.New("WEBKIT_CROSS_APP_DATA_REJECTED")
		}
		var raw []byte
		switch value := argument["WIRMessageDataKey"].(type) {
		case []byte:
			raw = value
		case string:
			raw = []byte(value)
		default:
			return errors.New("WEBKIT_DATA_INVALID")
		}
		if len(raw) > maxProtocolBytes || !json.Valid(raw) {
			return errors.New("WEBKIT_DATA_INVALID")
		}
		if w.trace {
			var metadata struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			_ = json.Unmarshal(raw, &metadata)
			slog.Info("WebKit message queued", "wire", w.identifier, "app", argument["WIRApplicationIdentifierKey"], "destination", argument["WIRDestinationKey"], "id", metadata.ID, "method", metadata.Method, "queuedBefore", len(w.messages))
		}
		select {
		case w.messages <- append(json.RawMessage{}, raw...):
		default:
			return errors.New("WEBKIT_EVENT_QUEUE_OVERFLOW")
		}
	case "_rpc_reportCurrentState:", "_rpc_reportConnectedDriverList:":
	default:
		return errors.New("WEBKIT_UNSUPPORTED_RPC_MESSAGE")
	}
	return nil
}
func (w *inspectorWire) wait(ctx context.Context, predicate func() bool) error {
	for {
		w.mu.Lock()
		if w.failure != nil {
			err := w.failure
			w.mu.Unlock()
			return err
		}
		if w.closed {
			w.mu.Unlock()
			return errors.New("WEBKIT_INSPECTOR_CLOSED")
		}
		ready := predicate()
		changed := w.changed
		w.mu.Unlock()
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}
func (w *inspectorWire) next(ctx context.Context) (json.RawMessage, error) {
	for {
		w.mu.Lock()
		if w.failure != nil {
			err := w.failure
			w.mu.Unlock()
			return nil, err
		}
		if w.closed {
			w.mu.Unlock()
			return nil, errors.New("WEBKIT_INSPECTOR_CLOSED")
		}
		changed := w.changed
		w.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		case message := <-w.messages:
			return message, nil
		}
	}
}
func (w *inspectorWire) close() error {
	w.closeMu.Lock()
	defer w.closeMu.Unlock()
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return w.closeErr
	}
	w.closed = true
	w.notify()
	w.mu.Unlock()
	err := w.conn.Close()
	if err != nil && !errors.Is(err, net.ErrClosed) {
		w.closeErr = err
	}
	return w.closeErr
}

type WebKitBrowser struct {
	app      string
	dial     func(context.Context) (io.ReadWriteCloser, error)
	verify   func(context.Context) (string, error)
	wire     *inspectorWire
	mu       sync.Mutex
	pages    map[*webKitPage]struct{}
	closed   bool
	closeMu  sync.Mutex
	closeErr error
}

func NewWebKitBrowser(ctx context.Context, app string, dial func(context.Context) (io.ReadWriteCloser, error), verify func(context.Context) (string, error)) (*WebKitBrowser, error) {
	ctx, cancel := context.WithDeadline(ctx, protocolDeadline(ctx))
	defer cancel()
	if !ValidApp(app) || dial == nil || verify == nil {
		return nil, errors.New("WEBKIT_EXPLICIT_APP_TRANSPORT_REQUIRED")
	}
	wire, err := openInspectorWire(ctx, app, dial)
	if err != nil {
		return nil, err
	}
	// A newly launched app may register after the relay's first inventory.
	// Keep the subscription alive so Targets sees the registration event.
	return &WebKitBrowser{app: app, dial: dial, verify: verify, wire: wire, pages: map[*webKitPage]struct{}{}}, nil
}
func (b *WebKitBrowser) application(ctx context.Context, wire *inspectorWire, discovery bool) (inspectorApp, error) {
	pid, err := b.verify(ctx)
	if err != nil {
		return inspectorApp{}, err
	}
	id := "PID:" + pid
	// A complete inventory can precede registration of a newly launched
	// WebView. Only discovery may report absence from this snapshot.
	var app inspectorApp
	var found bool
	if err := wire.wait(ctx, func() bool {
		app, found = wire.apps[id]
		return found || discovery && wire.appsListed
	}); err != nil {
		return inspectorApp{}, err
	}
	if !found {
		return inspectorApp{}, ErrNoTargets
	}
	// The relay routes by its own PID. The adapter already confirmed the installed
	// App is foreground; the relay's Bundle field can be a process label on
	// Simulator and is not treated as installed-bundle identity.
	if !app.Active {
		slog.Warn("WebKit native application relay rejected", "wire", wire.identifier, "traceId", executiontrace.TraceID(ctx),
			"nativeApp", b.app,
			"relayApp", app.ID, "relayPID", app.PID,
			"relayBundle", app.Bundle, "relayActive", app.Active)
		return inspectorApp{}, errors.New("WEBKIT_NATIVE_APP_PROCESS_NOT_ACTIVE")
	}
	return app, nil
}
func (b *WebKitBrowser) Targets(ctx context.Context) (Inventory, error) {
	ctx, cancel := context.WithDeadline(ctx, protocolDeadline(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = b.wire.close() })
	defer stop()
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return Inventory{}, errors.New("WEBKIT_BROWSER_CLOSED")
	}
	app, err := b.application(ctx, b.wire, true)
	if errors.Is(err, ErrNoTargets) {
		return Inventory{Targets: []Target{}, browser: b}, nil
	}
	if err != nil {
		return Inventory{}, err
	}
	b.wire.mu.Lock()
	version := b.wire.listing[app.ID]
	b.wire.mu.Unlock()
	if err := b.wire.send("_rpc_forwardGetListing:", map[string]any{"WIRApplicationIdentifierKey": app.ID}); err != nil {
		return Inventory{}, joinCloseError(err, b.wire.close())
	}
	if err := b.wire.wait(ctx, func() bool { return b.wire.listing[app.ID] > version }); err != nil {
		return Inventory{}, joinCloseError(err, b.wire.close())
	}
	b.wire.mu.Lock()
	pages := b.wire.pages[app.ID]
	entries := make([]inspectorPage, 0, len(pages))
	out := []Target{}
	for _, page := range pages {
		entries = append(entries, page)
		out = append(out, Target{TargetID: app.ID + "/" + page.Key, App: b.app, URL: page.URL, Title: page.Title})
	}
	b.wire.mu.Unlock()
	return Inventory{Targets: out, browser: b, attach: func(ctx context.Context, id string) (Page, error) {
		return b.attach(ctx, app, entries, id)
	}}, nil
}
func (b *WebKitBrowser) Attach(ctx context.Context, inventory Inventory, id string) (Page, error) {
	return inventory.attachPage(ctx, b, id)
}
func (b *WebKitBrowser) attach(ctx context.Context, inventoryApp inspectorApp, entries []inspectorPage, id string) (Page, error) {
	ctx, cancel := context.WithDeadline(ctx, protocolDeadline(ctx))
	defer cancel()
	found := false
	for _, entry := range entries {
		if inventoryApp.ID+"/"+entry.Key == id {
			found = true
		}
	}
	if !found {
		return nil, errors.New("WEBKIT_TARGET_NOT_OWNED")
	}
	wire, err := openInspectorWire(ctx, b.app, b.dial)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = wire.close() })
	defer stop()
	app, err := b.application(ctx, wire, false)
	if err != nil {
		return nil, joinCloseError(err, wire.close())
	}
	wire.mu.Lock()
	wire.selectedApp = app.ID
	wire.mu.Unlock()
	parts := strings.SplitN(id, "/", 2)
	if len(parts) != 2 || parts[0] != app.ID {
		return nil, joinCloseError(errors.New("WEBKIT_TARGET_INVALID"), wire.close())
	}
	if err := wire.send("_rpc_forwardGetListing:", map[string]any{"WIRApplicationIdentifierKey": app.ID}); err != nil {
		return nil, joinCloseError(err, wire.close())
	}
	if err := wire.wait(ctx, func() bool { _, found := wire.pages[app.ID]; return found }); err != nil {
		return nil, joinCloseError(err, wire.close())
	}
	wire.mu.Lock()
	page, ok := wire.pages[app.ID][parts[1]]
	wire.mu.Unlock()
	if !ok {
		return nil, joinCloseError(errors.New("WEBKIT_TARGET_INVALID"), wire.close())
	}
	sender := strings.ToUpper(store.ID("page"))
	if err := wire.send("_rpc_forwardSocketSetup:", map[string]any{"WIRApplicationIdentifierKey": app.ID, "WIRPageIdentifierKey": page.ID, "WIRSenderKey": sender, "WIRMessageDataTypeChunkSupportedKey": 0, "WIRAutomaticallyPause": false}); err != nil {
		return nil, joinCloseError(err, wire.close())
	}
	var target string
	var frames webKitFrames
	for target == "" {
		raw, err := wire.next(ctx)
		if err != nil {
			return nil, joinCloseError(err, wire.close())
		}
		var event struct {
			Method string `json:"method"`
			Params struct {
				TargetInfo struct {
					TargetID      string `json:"targetId"`
					Type          string `json:"type"`
					IsProvisional bool   `json:"isProvisional"`
				} `json:"targetInfo"`
			} `json:"params"`
		}
		if json.Unmarshal(raw, &event) != nil {
			return nil, joinCloseError(errors.New("WEBKIT_TARGET_EVENT_INVALID"), wire.close())
		}
		if event.Method == "Target.targetCreated" {
			info := event.Params.TargetInfo
			frames.targetEvent(event.Method, "", info.TargetID, info.Type)
			if info.Type == "page" && !info.IsProvisional {
				target = info.TargetID
			}
		}
	}
	result := &webKitPage{wire: wire, app: app, page: page, sender: sender, target: target, frames: frames}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, joinCloseError(errors.New("WEBKIT_BROWSER_CLOSED"), result.Close())
	}
	result.onClose = func() { b.mu.Lock(); delete(b.pages, result); b.mu.Unlock() }
	b.pages[result] = struct{}{}
	b.mu.Unlock()
	return result, nil
}
func (b *WebKitBrowser) Close() error {
	b.closeMu.Lock()
	defer b.closeMu.Unlock()
	b.mu.Lock()
	if b.closed {
		err := b.closeErr
		b.mu.Unlock()
		return err
	}
	b.closed = true
	pages := make([]*webKitPage, 0, len(b.pages))
	for page := range b.pages {
		pages = append(pages, page)
	}
	b.pages = nil
	b.mu.Unlock()
	failures := []error{}
	for _, page := range pages {
		if err := page.Close(); err != nil {
			failures = append(failures, err)
		}
	}
	if err := b.wire.close(); err != nil {
		failures = append(failures, err)
	}
	closeErr := errors.Join(failures...)
	b.mu.Lock()
	b.closeErr = closeErr
	b.mu.Unlock()
	return closeErr
}

type webKitPage struct {
	mu             sync.Mutex
	wire           *inspectorWire
	app            inspectorApp
	page           inspectorPage
	sender, target string
	next           int
	closed         bool
	onClose        func()
	frames         webKitFrames
}

func (p *webKitPage) Call(ctx context.Context, method string, params map[string]any, mutation bool) (json.RawMessage, error) {
	return p.call(ctx, p.target, method, params, mutation)
}
func (p *webKitPage) call(ctx context.Context, target, method string, params map[string]any, mutation bool) (json.RawMessage, error) {
	p.mu.Lock()
	var onClose func()
	defer func() {
		p.mu.Unlock()
		if onClose != nil {
			onClose()
		}
	}()
	if p.closed || ctx.Err() != nil {
		return nil, &DispatchError{Code: "WEBKIT_PAGE_CLOSED_BEFORE_SEND"}
	}
	deadline, cancel := protocolCallContext(ctx, mutation)
	defer cancel()
	p.next++
	innerID := p.next
	outerID := innerID + 1_000_000
	inner, _ := json.Marshal(map[string]any{"id": innerID, "method": method, "params": params})
	outer, _ := json.Marshal(map[string]any{"id": outerID, "method": "Target.sendMessageToTarget", "params": map[string]any{"targetId": target, "message": string(inner)}})
	stop := context.AfterFunc(deadline, func() { _ = p.wire.close() })
	defer stop()
	sendStarted := time.Now()
	sendStage := executiontrace.Stage(ctx, "webview.webkit.send")
	if err := p.wire.send("_rpc_forwardSocketData:", map[string]any{"WIRApplicationIdentifierKey": p.app.ID, "WIRPageIdentifierKey": p.page.ID, "WIRSessionIdentifierKey": p.sender, "WIRSenderKey": p.sender, "WIRSocketDataKey": outer}); err != nil {
		sendStage()
		p.closed = true
		closeErr := p.wire.close()
		if closeErr == nil {
			onClose = p.onClose
			p.onClose = nil
		}
		return nil, &DispatchError{Sent: mutation, Code: "WEBKIT_WRITE_FAILED", Cause: joinCloseError(err, closeErr)}
	}
	sendStage()
	sendDuration := time.Since(sendStarted)
	replyStage := executiontrace.Stage(ctx, "webview.webkit.reply")
	defer replyStage()
	if p.wire.trace {
		slog.InfoContext(ctx, "WebKit command sent", "wire", p.wire.identifier, "id", innerID, "method", method, "bytes", len(outer), "sendDurationNs", sendDuration.Nanoseconds(), "queued", len(p.wire.messages))
	}
	received := []string{}
	for {
		raw, err := p.wire.next(deadline)
		if err != nil {
			p.closed = true
			closeErr := p.wire.close()
			if closeErr == nil {
				onClose = p.onClose
				p.onClose = nil
			}
			slog.WarnContext(ctx, "WebKit command response unavailable", "method", method, "app", p.app.Bundle,
				"wire", p.wire.identifier, "target", p.target, "cause", err, "underlyingCause", errors.Unwrap(err), "closeError", closeErr, "contextError", deadline.Err(), "sendDurationNs", sendDuration.Nanoseconds(), "queued", len(p.wire.messages), "received", received)
			return nil, &DispatchError{Sent: mutation, Code: "WEBKIT_REPLY_UNAVAILABLE", Cause: joinCloseError(err, closeErr)}
		}
		var envelope struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Error  json.RawMessage `json:"error"`
			Params struct {
				TargetID   string `json:"targetId"`
				Message    string `json:"message"`
				TargetInfo struct {
					TargetID string `json:"targetId"`
					Type     string `json:"type"`
				} `json:"targetInfo"`
			} `json:"params"`
		}
		if json.Unmarshal(raw, &envelope) != nil {
			return nil, &DispatchError{Sent: mutation, Code: "WEBKIT_REPLY_INVALID"}
		}
		if len(received) < 16 {
			received = append(received, fmt.Sprintf("outer=%d method=%s target=%s", envelope.ID, envelope.Method, envelope.Params.TargetID))
		}
		if envelope.ID == outerID && len(envelope.Error) > 0 {
			return nil, &DispatchError{Sent: mutation, Code: "WEBKIT_OUTER_COMMAND_FAILED"}
		}
		p.frames.targetEvent(envelope.Method, envelope.Params.TargetID, envelope.Params.TargetInfo.TargetID, envelope.Params.TargetInfo.Type)
		if envelope.Method != "Target.dispatchMessageFromTarget" {
			continue
		}
		var reply struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal([]byte(envelope.Params.Message), &reply) != nil {
			return nil, &DispatchError{Sent: mutation, Code: "WEBKIT_INNER_REPLY_INVALID"}
		}
		if len(received) < 16 {
			received = append(received, fmt.Sprintf("inner=%d method=%s result=%t error=%t", reply.ID, reply.Method, len(reply.Result) > 0, len(reply.Error) > 0))
		}
		p.frames.event(envelope.Params.TargetID, reply.Method, reply.Params)
		if envelope.Params.TargetID != target || reply.ID != innerID {
			continue
		}
		if len(reply.Error) > 0 || len(reply.Result) == 0 {
			return nil, &DispatchError{Sent: mutation, Code: "WEBKIT_COMMAND_FAILED"}
		}
		return reply.Result, nil
	}
}
func (p *webKitPage) Close() error {
	p.mu.Lock()
	p.closed = true
	err := p.wire.close()
	callback := p.onClose
	if err == nil {
		p.onClose = nil
	}
	p.mu.Unlock()
	if callback != nil && err == nil {
		callback()
	}
	return err
}

var _ Browser = (*WebKitBrowser)(nil)
var _ Page = (*webKitPage)(nil)
