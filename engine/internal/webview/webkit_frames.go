package webview

import (
	"context"
	"encoding/json"
	"errors"
)

type webKitNode struct {
	ID             int          `json:"nodeId"`
	FrameID        string       `json:"frameId"`
	ContentFrameID string       `json:"contentFrameId"`
	Document       *webKitNode  `json:"contentDocument"`
	Children       []webKitNode `json:"children"`
	Shadows        []webKitNode `json:"shadowRoots"`
}
type webKitContext struct {
	ID      int    `json:"id"`
	Type    string `json:"type"`
	FrameID string `json:"frameId"`
}
type webKitFrames struct {
	enabled  map[string]bool
	targets  map[string]string
	nodes    map[string]map[int]webKitNode
	contexts map[string]map[int]webKitContext
}

func (f *webKitFrames) init() {
	if f.enabled == nil {
		f.enabled = map[string]bool{}
		f.targets = map[string]string{}
		f.nodes = map[string]map[int]webKitNode{}
		f.contexts = map[string]map[int]webKitContext{}
	}
}

func (f *webKitFrames) targetEvent(method, id, created, kind string) {
	f.init()
	if method == "Target.targetCreated" {
		f.targets[created] = kind
	}
	if method == "Target.targetDestroyed" {
		delete(f.targets, id)
		delete(f.contexts, id)
		delete(f.nodes, id)
		delete(f.enabled, id)
	}
}
func (f *webKitFrames) node(target string, node webKitNode) {
	f.init()
	if f.nodes[target] == nil {
		f.nodes[target] = map[int]webKitNode{}
	}
	if node.ID != 0 {
		f.nodes[target][node.ID] = node
	}
	if node.Document != nil {
		f.node(target, *node.Document)
	}
	for _, n := range node.Children {
		f.node(target, n)
	}
	for _, n := range node.Shadows {
		f.node(target, n)
	}
}
func (f *webKitFrames) event(target, method string, raw json.RawMessage) {
	f.init()
	switch method {
	case "Runtime.executionContextCreated":
		var v struct {
			Context webKitContext `json:"context"`
		}
		if json.Unmarshal(raw, &v) == nil && v.Context.ID != 0 {
			if f.contexts[target] == nil {
				f.contexts[target] = map[int]webKitContext{}
			}
			f.contexts[target][v.Context.ID] = v.Context
		}
	case "Runtime.executionContextsCleared":
		delete(f.contexts, target)
	case "Page.frameNavigated", "Page.frameDetached":
		var v struct {
			FrameID string `json:"frameId"`
			Frame   struct {
				ID string `json:"id"`
			} `json:"frame"`
		}
		if json.Unmarshal(raw, &v) == nil {
			id := v.FrameID
			if id == "" {
				id = v.Frame.ID
			}
			for _, contexts := range f.contexts {
				for key, c := range contexts {
					if c.FrameID == id {
						delete(contexts, key)
					}
				}
			}
		}
	case "DOM.documentUpdated":
		delete(f.nodes, target)
	case "DOM.setChildNodes":
		var v struct {
			Nodes []webKitNode `json:"nodes"`
		}
		if json.Unmarshal(raw, &v) == nil {
			for _, node := range v.Nodes {
				f.node(target, node)
			}
		}
	}
}

type webKitFramePage struct {
	connection *webKitPage
	target     string
}

func (p *webKitFramePage) Call(ctx context.Context, method string, params map[string]any, mutation bool) (json.RawMessage, error) {
	return p.connection.call(ctx, p.target, method, params, mutation)
}
func (p *webKitFramePage) Close() error { return nil } // closed with its owned page relay
func (p *webKitFramePage) FrameDocument(ctx context.Context, host string, url string) (FrameDocument, error) {
	return p.connection.frameDocument(ctx, p.target, host, url)
}
func (p *webKitPage) FrameDocument(ctx context.Context, host string, url string) (FrameDocument, error) {
	return p.frameDocument(ctx, p.target, host, url)
}

func (p *webKitPage) enableFrames(ctx context.Context, target string) error {
	p.mu.Lock()
	enabled := p.frames.enabled[target]
	p.mu.Unlock()
	if enabled {
		return nil
	}
	if target == p.target {
		if _, err := p.call(ctx, target, "Page.enable", map[string]any{}, false); err != nil {
			return err
		}
	}
	if _, err := p.call(ctx, target, "Runtime.enable", map[string]any{}, false); err != nil {
		return err
	}
	raw, err := p.call(ctx, target, "DOM.getDocument", map[string]any{}, false)
	if err != nil {
		return err
	}
	var v struct {
		Root webKitNode `json:"root"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Root.ID == 0 {
		return errors.New("WEBVIEW_FRAME_DOM_UNAVAILABLE")
	}
	p.mu.Lock()
	p.frames.node(target, v.Root)
	p.frames.enabled[target] = true
	p.mu.Unlock()
	return nil
}

// A same-process iframe commit evicts the execution context the first
// document resolution raced with (frameNavigated clears it), then creates the
// committed document's context. WebKit's inspector delivers both facts only
// as asynchronous events, and this connection drains events inside its
// serialized command loop — so the wait must pump the wire itself while no
// command is in flight. The readiness signal is that exact eviction/creation
// pair: a frame whose context is never replaced, or whose load failed
// outright, never satisfies it and the original failure stands. Holding p.mu
// across the pump keeps every other command out, so nothing else consumes or
// observes these events mid-wait; the protocol deadline in ctx bounds it.
func (p *webKitPage) awaitFrameDocument(ctx context.Context, frameID string, stale map[int]bool) error {
	ctx, cancel := context.WithDeadline(ctx, protocolDeadline(ctx))
	defer cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	for {
		contexts := p.frames.contexts
		ready := false
		for _, table := range contexts {
			for id, c := range table {
				if c.FrameID == frameID && c.Type == "normal" && !stale[id] {
					ready = true
				}
			}
		}
		replaced := true
	outer:
		for id := range stale {
			for _, table := range contexts {
				if _, kept := table[id]; kept {
					replaced = false
					break outer
				}
			}
		}
		if ready && replaced {
			return nil
		}
		raw, err := p.wire.next(ctx)
		if err != nil {
			return err
		}
		var envelope struct {
			Method string `json:"method"`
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
			continue
		}
		p.frames.targetEvent(envelope.Method, envelope.Params.TargetID, envelope.Params.TargetInfo.TargetID, envelope.Params.TargetInfo.Type)
		if envelope.Method != "Target.dispatchMessageFromTarget" {
			continue
		}
		var inner struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal([]byte(envelope.Params.Message), &inner) != nil {
			continue
		}
		p.frames.event(envelope.Params.TargetID, inner.Method, inner.Params)
	}
}

func (p *webKitPage) frameContext(ctx context.Context, target, host string) (string, string, webKitContext, map[int]bool, error) {
	if err := p.enableFrames(ctx, target); err != nil {
		return "", "", webKitContext{}, nil, err
	}
	raw, err := p.call(ctx, target, "DOM.requestNode", map[string]any{"objectId": host}, false)
	if err != nil {
		return "", "", webKitContext{}, nil, err
	}
	var v struct {
		NodeID int `json:"nodeId"`
	}
	if json.Unmarshal(raw, &v) != nil || v.NodeID == 0 {
		return "", "", webKitContext{}, nil, errors.New("WEBVIEW_FRAME_OWNER_UNAVAILABLE")
	}
	p.mu.Lock()
	node := p.frames.nodes[target][v.NodeID]
	targets := []string{target}
	for id, kind := range p.frames.targets {
		if kind == "frame" && id != target {
			targets = append(targets, id)
		}
	}
	p.mu.Unlock()
	id := node.ContentFrameID
	if id == "" && node.Document != nil {
		id = node.Document.FrameID
	}
	if id == "" {
		return "", "", webKitContext{}, nil, errors.New("WEBVIEW_FRAME_IDENTITY_UNAVAILABLE")
	}
	var found webKitContext
	var session string
	for _, candidateTarget := range targets {
		if err := p.enableFrames(ctx, candidateTarget); err != nil {
			return "", "", webKitContext{}, nil, err
		}
		p.mu.Lock()
		for _, c := range p.frames.contexts[candidateTarget] {
			if c.FrameID == id && c.Type == "normal" {
				if found.ID != 0 {
					p.mu.Unlock()
					return "", "", webKitContext{}, nil, errors.New("WEBVIEW_FRAME_CONTEXT_AMBIGUOUS")
				}
				found = c
				session = candidateTarget
			}
		}
		p.mu.Unlock()
	}
	if found.ID == 0 {
		return "", "", webKitContext{}, nil, errors.New("WEBVIEW_FRAME_CONTEXT_UNAVAILABLE")
	}
	p.mu.Lock()
	stale := map[int]bool{}
	for _, table := range p.frames.contexts {
		for contextID, context := range table {
			if context.FrameID == id {
				stale[contextID] = true
			}
		}
	}
	p.mu.Unlock()
	return id, session, found, stale, nil
}
func (p *webKitPage) frameDocument(ctx context.Context, target, host, url string) (FrameDocument, error) {
	frameID, session, c, stale, err := p.frameContext(ctx, target, host)
	if err != nil {
		return FrameDocument{}, err
	}
	params := map[string]any{"expression": frameDocumentExpression(url), "contextId": c.ID, "returnByValue": false, "objectGroup": "vilox"}
	raw, err := p.call(ctx, session, "Runtime.evaluate", params, false)
	if err != nil {
		return FrameDocument{}, err
	}
	object, err := remoteObject(raw)
	if err != nil {
		if waitErr := p.awaitFrameDocument(ctx, frameID, stale); waitErr == nil {
			_, session, c, _, err = p.frameContext(ctx, target, host)
			if err != nil {
				return FrameDocument{}, err
			}
			params["contextId"] = c.ID
			raw, err = p.call(ctx, session, "Runtime.evaluate", params, false)
			if err != nil {
				return FrameDocument{}, err
			}
			object, err = remoteObject(raw)
		}
		if err != nil {
			return FrameDocument{}, err
		}
	}
	return FrameDocument{Page: &webKitFramePage{p, session}, ObjectID: object}, nil
}
