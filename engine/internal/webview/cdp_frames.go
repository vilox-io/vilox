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
func (p *cdpFramePage) FrameDocument(ctx context.Context, host string) (FrameDocument, error) {
	return p.connection.frameDocument(ctx, p.session, host)
}
func (p *cdpFramePage) ValidateFrame(ctx context.Context, host string, frame FrameDocument) error {
	return p.connection.validateFrame(ctx, p.session, host, frame)
}
func (p *CDPPage) FrameDocument(ctx context.Context, host string) (FrameDocument, error) {
	return p.frameDocument(ctx, "", host)
}
func (p *CDPPage) ValidateFrame(ctx context.Context, host string, frame FrameDocument) error {
	return p.validateFrame(ctx, "", host, frame)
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
func (p *CDPPage) frameContext(ctx context.Context, session, host string) (string, string, cdpContext, error) {
	if err := p.enableFrames(ctx, session); err != nil {
		return "", "", cdpContext{}, err
	}
	raw, err := p.call(ctx, session, "DOM.describeNode", map[string]any{"objectId": host, "depth": 0}, false)
	if err != nil {
		return "", "", cdpContext{}, err
	}
	var v struct {
		Node struct {
			FrameID string `json:"frameId"`
		} `json:"node"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Node.FrameID == "" {
		return "", "", cdpContext{}, errors.New("WEBVIEW_FRAME_IDENTITY_UNAVAILABLE")
	}
	p.mu.Lock()
	childSession := p.frames.sessions[v.Node.FrameID]
	p.mu.Unlock()
	if childSession == "" {
		childSession = session
	}
	if err := p.enableFrames(ctx, childSession); err != nil {
		return "", "", cdpContext{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var found cdpContext
	for _, candidate := range p.frames.contexts[childSession] {
		if candidate.Aux.FrameID == v.Node.FrameID && candidate.Aux.IsDefault {
			if found.ID != 0 {
				return "", "", cdpContext{}, errors.New("WEBVIEW_FRAME_CONTEXT_AMBIGUOUS")
			}
			found = candidate
		}
	}
	if found.ID == 0 {
		return "", "", cdpContext{}, errors.New("WEBVIEW_FRAME_CONTEXT_UNAVAILABLE")
	}
	return v.Node.FrameID, childSession, found, nil
}
func cdpContextIdentity(c cdpContext) string { return strconv.Itoa(c.ID) + ":" + c.UniqueID }
func (p *CDPPage) frameDocument(ctx context.Context, session, host string) (FrameDocument, error) {
	id, target, c, err := p.frameContext(ctx, session, host)
	if err != nil {
		return FrameDocument{}, err
	}
	params := map[string]any{"expression": "document", "contextId": c.ID, "returnByValue": false, "objectGroup": "vilox"}
	raw, err := p.call(ctx, target, "Runtime.evaluate", params, false)
	if err != nil {
		return FrameDocument{}, err
	}
	object, err := remoteObject(raw)
	if err != nil {
		return FrameDocument{}, err
	}
	return FrameDocument{Page: &cdpFramePage{p, target}, ObjectID: object, FrameID: id, ContextID: cdpContextIdentity(c), SessionID: target}, nil
}
func (p *CDPPage) validateFrame(ctx context.Context, session, host string, frame FrameDocument) error {
	id, target, c, err := p.frameContext(ctx, session, host)
	if err != nil {
		return err
	}
	if id != frame.FrameID || target != frame.SessionID || cdpContextIdentity(c) != frame.ContextID {
		return errors.New("WEBVIEW_FRAME_CONTEXT_CHANGED")
	}
	return nil
}
