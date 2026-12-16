package webview

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
)

type cdpContext struct {
	ID       int    `json:"id"`
	UniqueID string `json:"uniqueId"`
	Aux      struct {
		FrameID   string `json:"frameId"`
		IsDefault bool   `json:"isDefault"`
	} `json:"auxData"`
}
type cdpFrames struct {
	enabled  map[string]bool
	contexts map[string]map[int]cdpContext
	sessions map[string]string // iframe target/frame ID -> attached session
}

func (f *cdpFrames) event(session, method string, raw json.RawMessage) {
	if f.contexts == nil {
		f.contexts = map[string]map[int]cdpContext{}
		f.sessions = map[string]string{}
		f.enabled = map[string]bool{}
	}
	switch method {
	case "Runtime.executionContextCreated":
		var v struct {
			Context cdpContext `json:"context"`
		}
		if json.Unmarshal(raw, &v) == nil && v.Context.ID != 0 {
			if f.contexts[session] == nil {
				f.contexts[session] = map[int]cdpContext{}
			}
			f.contexts[session][v.Context.ID] = v.Context
		}
	case "Runtime.executionContextDestroyed":
		var v struct {
			ID int `json:"executionContextId"`
		}
		if json.Unmarshal(raw, &v) == nil {
			delete(f.contexts[session], v.ID)
		}
	case "Runtime.executionContextsCleared":
		delete(f.contexts, session)
	case "Target.attachedToTarget":
		var v struct {
			SessionID string `json:"sessionId"`
			Target    struct {
				ID   string `json:"targetId"`
				Type string `json:"type"`
			} `json:"targetInfo"`
		}
		if json.Unmarshal(raw, &v) == nil && v.Target.Type == "iframe" {
			f.sessions[v.Target.ID] = v.SessionID
		}
	case "Target.detachedFromTarget":
		var v struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(raw, &v) == nil {
			delete(f.contexts, v.SessionID)
			delete(f.enabled, v.SessionID)
			for id, s := range f.sessions {
				if s == v.SessionID {
					delete(f.sessions, id)
				}
			}
		}
	}
}

type cdpFramePage struct {
	connection *CDPPage
	session    string
}

func (p *cdpFramePage) Call(ctx context.Context, method string, params map[string]any, mutation bool) (json.RawMessage, error) {
	return p.connection.call(ctx, p.session, method, params, mutation)
}
func (p *cdpFramePage) Close() error { return nil } // session is owned by the parent page connection
func (p *cdpFramePage) FrameDocument(ctx context.Context, host string, url string) (FrameDocument, error) {
	return p.connection.frameDocument(ctx, p.session, host, url)
}
func (p *CDPPage) FrameDocument(ctx context.Context, host string, url string) (FrameDocument, error) {
	return p.frameDocument(ctx, "", host, url)
}

func (p *CDPPage) enableFrames(ctx context.Context, session string) error {
	p.mu.Lock()
	enabled := p.frames.enabled[session]
	p.mu.Unlock()
	if enabled {
		return nil
	}
	// Flattened attachment keeps cross-process iframe sessions on this exact
	// App-owned connection. It never opens a URL-selected debugger endpoint.
	if _, err := p.call(ctx, session, "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true}, false); err != nil {
		return err
	}
	if _, err := p.call(ctx, session, "Runtime.enable", map[string]any{}, false); err != nil {
		return err
	}
	p.mu.Lock()
	p.frames.enabled[session] = true
	p.mu.Unlock()
	return nil
}
func (p *CDPPage) frameContext(ctx context.Context, session, host string) (string, string, cdpContext, map[string]bool, error) {
	if err := p.enableFrames(ctx, session); err != nil {
		return "", "", cdpContext{}, nil, err
	}
	raw, err := p.call(ctx, session, "DOM.describeNode", map[string]any{"objectId": host, "depth": 0}, false)
	if err != nil {
		return "", "", cdpContext{}, nil, err
	}
	var v struct {
		Node struct {
			FrameID string `json:"frameId"`
		} `json:"node"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Node.FrameID == "" {
		return "", "", cdpContext{}, nil, errors.New("WEBVIEW_FRAME_IDENTITY_UNAVAILABLE")
	}
	p.mu.Lock()
	childSession := p.frames.sessions[v.Node.FrameID]
	p.mu.Unlock()
	if childSession == "" {
		childSession = session
	}
	if err := p.enableFrames(ctx, childSession); err != nil {
		return "", "", cdpContext{}, nil, err
	}
	p.mu.Lock()
	var found cdpContext
	for _, candidate := range p.frames.contexts[childSession] {
		if candidate.Aux.FrameID == v.Node.FrameID && candidate.Aux.IsDefault {
			if found.ID != 0 {
				p.mu.Unlock()
				return "", "", cdpContext{}, nil, errors.New("WEBVIEW_FRAME_CONTEXT_AMBIGUOUS")
			}
			found = candidate
		}
	}
	if found.ID == 0 {
		p.mu.Unlock()
		return "", "", cdpContext{}, nil, errors.New("WEBVIEW_FRAME_CONTEXT_UNAVAILABLE")
	}
	// CDP execution context ids are only unique within their session, so the
	// eviction set keys by session and id together.
	stale := map[string]bool{}
	for contextSession, table := range p.frames.contexts {
		for contextID, candidate := range table {
			if candidate.Aux.FrameID == v.Node.FrameID {
				stale[contextSession+"\x00"+strconv.Itoa(contextID)] = true
			}
		}
	}
	p.mu.Unlock()
	return v.Node.FrameID, childSession, found, stale, nil
}
func (p *CDPPage) frameDocument(ctx context.Context, session, host, url string) (FrameDocument, error) {
	frameID, target, c, stale, err := p.frameContext(ctx, session, host)
	if err != nil {
		return FrameDocument{}, err
	}
	params := map[string]any{"expression": frameDocumentExpression(url), "contextId": c.ID, "returnByValue": false, "objectGroup": "vilox"}
	raw, err := p.call(ctx, target, "Runtime.evaluate", params, false)
	if err != nil {
		return FrameDocument{}, err
	}
	object, err := remoteObject(raw)
	if err != nil {
		if waitErr := p.awaitFrameDocument(ctx, frameID, stale); waitErr == nil {
			_, target, c, _, err = p.frameContext(ctx, session, host)
			if err != nil {
				return FrameDocument{}, err
			}
			params["contextId"] = c.ID
			raw, err = p.call(ctx, target, "Runtime.evaluate", params, false)
			if err != nil {
				return FrameDocument{}, err
			}
			object, err = remoteObject(raw)
		}
		if err != nil {
			return FrameDocument{}, err
		}
	}
	return FrameDocument{Page: &cdpFramePage{p, target}, ObjectID: object}, nil
}

// Same-process and cross-process frame navigation both rotate the frame's
// default execution context only through asynchronous events, and this
// connection reads events inside its serialized command loop — so the wait
// pumps the socket itself while no command is in flight. The readiness signal
// mirrors the WebKit wait: every context the resolution raced with is gone
// and a fresh default context for the frame exists. A frame whose context is
// never replaced, or whose navigation never commits, never satisfies it and
// the original failure stands. Holding p.mu across the pump keeps every other
// command out, so nothing else consumes these events mid-wait; the protocol
// deadline in ctx bounds it.
func (p *CDPPage) awaitFrameDocument(ctx context.Context, frameID string, stale map[string]bool) error {
	ctx, cancel := context.WithDeadline(ctx, protocolDeadline(ctx))
	defer cancel()
	p.mu.Lock()
	var onClose func()
	defer func() {
		p.mu.Unlock()
		if onClose != nil {
			onClose()
		}
	}()
	if p.closed {
		return errors.New("WEBVIEW_PROTOCOL_CLOSED_BEFORE_SEND")
	}
	deadline, _ := ctx.Deadline()
	stop := context.AfterFunc(ctx, func() { _ = p.closeConn() })
	defer stop()
	for {
		ready := false
		for session, table := range p.frames.contexts {
			for id, candidate := range table {
				if candidate.Aux.FrameID == frameID && candidate.Aux.IsDefault && !stale[session+"\x00"+strconv.Itoa(id)] {
					ready = true
				}
			}
		}
		replaced := true
	outer:
		for key := range stale {
			for session, table := range p.frames.contexts {
				for id := range table {
					if session+"\x00"+strconv.Itoa(id) == key {
						replaced = false
						break outer
					}
				}
			}
		}
		if ready && replaced {
			return nil
		}
		_ = p.conn.SetReadDeadline(deadline)
		_, body, err := p.conn.ReadMessage()
		if err != nil {
			// A read deadline or transport failure leaves no websocket frame
			// boundary to trust, mirroring the command loop's close semantics.
			p.closed = true
			closeErr := p.closeConn()
			if closeErr == nil {
				onClose = p.onClose
				p.onClose = nil
			}
			if closeErr != nil {
				return errors.Join(err, closeErr)
			}
			return err
		}
		var message struct {
			SessionID string          `json:"sessionId"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
		}
		if json.Unmarshal(body, &message) != nil {
			continue
		}
		p.frames.event(message.SessionID, message.Method, message.Params)
	}
}
