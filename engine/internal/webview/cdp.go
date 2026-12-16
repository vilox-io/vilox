package webview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/internal/executiontrace"

	"github.com/gorilla/websocket"
)

const maxProtocolBytes = 8 << 20

// CDPPage is a serial, single-send protocol connection. A write error may be a
// partial write and is therefore uncertain for a mutating command.
type CDPPage struct {
	mu        sync.Mutex
	conn      *websocket.Conn
	next      int
	closed    bool
	closeOnce sync.Once
	closeErr  error
	onClose   func()
	frames    cdpFrames
}

func NewCDPPage(ctx context.Context, endpoint string) (*CDPPage, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "ws" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Hostname() != "127.0.0.1" || !strings.HasPrefix(u.Path, "/devtools/page/") {
		return nil, errors.New("WEBVIEW_LOCAL_ENDPOINT_REQUIRED")
	}
	dialer := websocket.Dialer{Proxy: nil, HandshakeTimeout: 5 * time.Second}
	conn, response, err := dialer.DialContext(ctx, endpoint, nil)
	if response != nil && response.Body != nil {
		response.Body.Close()
	}
	if err != nil {
		return nil, errors.New("WEBVIEW_PROTOCOL_CONNECT_FAILED")
	}
	conn.SetReadLimit(maxProtocolBytes)
	return &CDPPage{conn: conn}, nil
}

func protocolDeadline(ctx context.Context) time.Time {
	deadline := time.Now().Add(8 * time.Second)
	if value, ok := ctx.Deadline(); ok && value.Before(deadline) {
		deadline = value
	}
	return deadline
}

// Cancellation stops admission and read-only work. A mutation already admitted
// at the single-send boundary keeps its reply drain under the original protocol
// deadline, so cancellation cannot discard an actual completion a moment later.
// Deadline/transport loss still returns Sent:true; no request is repeated.
func protocolCallContext(ctx context.Context, mutation bool) (context.Context, context.CancelFunc) {
	deadline := protocolDeadline(ctx)
	if mutation {
		ctx = context.WithoutCancel(ctx)
	}
	return context.WithDeadline(ctx, deadline)
}

func (p *CDPPage) Call(ctx context.Context, method string, params map[string]any, mutation bool) (json.RawMessage, error) {
	return p.call(ctx, "", method, params, mutation)
}

func (p *CDPPage) closeConn() error {
	p.closeOnce.Do(func() {
		p.closeErr = p.conn.Close()
	})
	return p.closeErr
}

func (p *CDPPage) call(ctx context.Context, session string, method string, params map[string]any, mutation bool) (json.RawMessage, error) {
	p.mu.Lock()
	var onClose func()
	defer func() {
		p.mu.Unlock()
		if onClose != nil {
			onClose()
		}
	}()
	if p.closed || ctx.Err() != nil {
		return nil, &DispatchError{Code: "WEBVIEW_PROTOCOL_CLOSED_BEFORE_SEND"}
	}
	callCtx, cancel := protocolCallContext(ctx, mutation)
	defer cancel()
	p.next++
	id := p.next
	deadline, _ := callCtx.Deadline()
	_ = p.conn.SetWriteDeadline(deadline)
	_ = p.conn.SetReadDeadline(deadline)
	stop := context.AfterFunc(callCtx, func() { _ = p.closeConn() })
	defer stop()
	request := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		request["sessionId"] = session
	}
	if err := p.conn.WriteJSON(request); err != nil {
		p.closed = true
		closeErr := p.closeConn()
		if closeErr == nil {
			onClose = p.onClose
			p.onClose = nil
		}
		cause := error(err)
		if closeErr != nil {
			cause = errors.Join(err, closeErr)
		}
		return nil, &DispatchError{Sent: mutation, Code: "WEBVIEW_PROTOCOL_WRITE_FAILED", Cause: cause}
	}
	for {
		_, body, err := p.conn.ReadMessage()
		if err != nil {
			p.closed = true
			closeErr := p.closeConn()
			if closeErr == nil {
				onClose = p.onClose
				p.onClose = nil
			}
			cause := error(err)
			if closeErr != nil {
				cause = errors.Join(err, closeErr)
			}
			return nil, &DispatchError{Sent: mutation, Code: "WEBVIEW_PROTOCOL_REPLY_UNAVAILABLE", Cause: cause}
		}
		var message struct {
			ID        int             `json:"id"`
			SessionID string          `json:"sessionId"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			Result    json.RawMessage `json:"result"`
			Error     json.RawMessage `json:"error"`
		}
		if json.Unmarshal(body, &message) != nil {
			return nil, &DispatchError{Sent: mutation, Code: "WEBVIEW_PROTOCOL_INVALID_REPLY"}
		}
		p.frames.event(message.SessionID, message.Method, message.Params)
		if message.ID != id {
			continue
		}
		if len(message.Error) > 0 || len(message.Result) == 0 {
			return nil, &DispatchError{Sent: mutation, Code: "WEBVIEW_PROTOCOL_COMMAND_FAILED"}
		}
		return message.Result, nil
	}
}

func (p *CDPPage) Close() error {
	p.mu.Lock()
	p.closed = true
	err := p.closeConn()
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

// CDPBrowser only connects to an adapter-created local forward. verify confirms
// the selected App is still foreground before every call.
type CDPBrowser struct {
	base       string
	app        string
	verify     func(context.Context) error
	closeRoute func(context.Context) error
	mu         sync.Mutex
	pages      map[*CDPPage]struct{}
	closed     bool
	closeMu    sync.Mutex
	closeErr   error
}

func NewCDPBrowser(base, app string, verify func(context.Context) error, closeRoute func(context.Context) error) (*CDPBrowser, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Path != "" || u.RawQuery != "" || u.User != nil || verify == nil || closeRoute == nil {
		return nil, errors.New("WEBVIEW_OWNED_LOCAL_FORWARD_REQUIRED")
	}
	return &CDPBrowser{base: base, app: app, verify: verify, closeRoute: closeRoute, pages: map[*CDPPage]struct{}{}}, nil
}

func (b *CDPBrowser) verifyOpen(ctx context.Context) error {
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return errors.New("WEBVIEW_BROWSER_CLOSED")
	}
	return b.verify(ctx)
}

type cdpTarget struct {
	Target
	Path string
}

func (b *CDPBrowser) inventory(ctx context.Context) ([]cdpTarget, error) {
	if err := b.verifyOpen(ctx); err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, "GET", b.base+"/json/list", nil)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return nil, errors.New("WEBVIEW_TARGET_INVENTORY_UNAVAILABLE")
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return nil, errors.New("WEBVIEW_TARGET_INVENTORY_UNAVAILABLE")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20+1))
	if err != nil || len(body) > 1<<20 {
		return nil, errors.New("WEBVIEW_TARGET_INVENTORY_BUDGET")
	}
	if trace := executiontrace.TraceID(ctx); trace != "" {
		slog.InfoContext(ctx, "webview_inventory_received", "traceId", trace, "body", string(body))
	}
	var entries []struct {
		ID, Type, Title, URL string
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if json.Unmarshal(body, &entries) != nil || len(entries) > 128 {
		return nil, errors.New("WEBVIEW_TARGET_INVENTORY_INVALID")
	}
	seen := map[string]bool{}
	targets := []cdpTarget{}
	for _, entry := range entries {
		if entry.Type != "page" {
			continue
		}
		remote, err := url.Parse(entry.WebSocketDebuggerURL)
		if err != nil || remote.Scheme != "ws" || remote.User != nil || remote.RawQuery != "" || remote.Fragment != "" || !strings.HasPrefix(remote.Path, "/devtools/page/") || entry.ID == "" || seen[entry.ID] {
			return nil, errors.New("WEBVIEW_TARGET_INVENTORY_INVALID")
		}
		seen[entry.ID] = true
		targets = append(targets, cdpTarget{Target{TargetID: entry.ID, App: b.app, URL: entry.URL, Title: entry.Title}, remote.EscapedPath()})
	}
	return targets, nil
}
func (b *CDPBrowser) Targets(ctx context.Context) (Inventory, error) {
	entries, err := b.inventory(ctx)
	if err != nil {
		return Inventory{}, err
	}
	out := []Target{}
	for _, entry := range entries {
		out = append(out, entry.Target)
	}
	return Inventory{Targets: out, browser: b, attach: func(ctx context.Context, id string) (Page, error) {
		return b.attach(ctx, entries, id)
	}}, nil
}
func (b *CDPBrowser) Attach(ctx context.Context, inventory Inventory, id string) (Page, error) {
	return inventory.attachPage(ctx, b, id)
}
func (b *CDPBrowser) attach(ctx context.Context, entries []cdpTarget, id string) (Page, error) {
	for _, entry := range entries {
		if entry.TargetID == id {
			page, err := NewCDPPage(ctx, "ws"+strings.TrimPrefix(b.base, "http")+entry.Path)
			if err != nil {
				return nil, err
			}
			b.mu.Lock()
			if b.closed {
				b.mu.Unlock()
				closeErr := page.Close()
				if closeErr != nil {
					return nil, errors.Join(errors.New("WEBVIEW_BROWSER_CLOSED"), closeErr)
				}
				return nil, errors.New("WEBVIEW_BROWSER_CLOSED")
			}
			page.onClose = func() { b.mu.Lock(); delete(b.pages, page); b.mu.Unlock() }
			b.pages[page] = struct{}{}
			b.mu.Unlock()
			return page, nil
		}
	}
	return nil, errors.New("WEBVIEW_TARGET_NOT_OWNED")
}
func (b *CDPBrowser) Close() error {
	b.closeMu.Lock()
	defer b.closeMu.Unlock()
	b.mu.Lock()
	if b.closed {
		err := b.closeErr
		b.mu.Unlock()
		return err
	}
	b.closed = true
	pages := make([]*CDPPage, 0, len(b.pages))
	for page := range b.pages {
		pages = append(pages, page)
	}
	b.pages = nil
	b.mu.Unlock()
	var failures []error
	for _, page := range pages {
		if err := page.Close(); err != nil {
			failures = append(failures, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	routeErr := b.closeRoute(ctx)
	cancel()
	if routeErr != nil {
		failures = append(failures, routeErr)
	}
	var closeErr error
	if len(failures) > 0 {
		closeErr = fmt.Errorf("WEBVIEW_CLOSE_FAILED: %w", errors.Join(failures...))
	}
	b.mu.Lock()
	b.closeErr = closeErr
	b.mu.Unlock()
	return closeErr
}
