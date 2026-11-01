package webview

import (
	"context"
	"encoding/json"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// This is the public WebKit Inspector plist/Target/DOM/Runtime protocol, not
// Playwright's patched DOM.describeNode command and not a device receipt.
func webKitFrameProtocol(t *testing.T, remote, loseReply bool) (*webKitPage, *atomic.Int64, *atomic.Bool) {
	t.Helper()
	client, server := net.Pipe()
	resources := &resourcesDouble{closed: map[string]bool{}}
	wire := &inspectorWire{conn: client, apps: map[string]inspectorApp{}, pages: map[string]map[string]inspectorPage{}, listing: map[string]uint64{}, changed: make(chan struct{}), messages: make(chan json.RawMessage, 256), done: make(chan struct{}), resources: resources, resource: "test-inspector", selectedApp: "PID:10"}
	p := &webKitPage{wire: wire, app: inspectorApp{ID: "PID:10"}, page: inspectorPage{ID: 7}, sender: "owned-sender", target: "owned-page"}
	go wire.readLoop()
	mutations, replace := &atomic.Int64{}, &atomic.Bool{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		send := func(v any) error {
			raw, _ := json.Marshal(v)
			return plistFrame(server, map[string]any{"__selector": "_rpc_applicationSentData:", "__argument": map[string]any{"WIRApplicationIdentifierKey": "PID:10", "WIRMessageDataKey": raw}})
		}
		event := func(target, method string, params any) error {
			raw, _ := json.Marshal(map[string]any{"method": method, "params": params})
			return send(map[string]any{"method": "Target.dispatchMessageFromTarget", "params": map[string]any{"targetId": target, "message": string(raw)}})
		}
		childTarget := "owned-page"
		if remote {
			childTarget = "owned-frame-target"
		}
		contextID := 41
		for {
			msg, err := readPlist(server)
			if err != nil {
				return
			}
			arg, _ := msg["__argument"].(map[string]any)
			raw, _ := arg["WIRSocketDataKey"].([]byte)
			var outer struct {
				ID     int `json:"id"`
				Params struct {
					Target  string `json:"targetId"`
					Message string `json:"message"`
				} `json:"params"`
			}
			var inner struct {
				ID     int            `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if json.Unmarshal(raw, &outer) != nil || json.Unmarshal([]byte(outer.Params.Message), &inner) != nil {
				return
			}
			result := any(map[string]any{})
			switch inner.Method {
			case "Page.enable":
				if outer.Params.Target != "owned-page" {
					return
				}
				if remote {
					if send(map[string]any{"method": "Target.targetCreated", "params": map[string]any{"targetInfo": map[string]any{"targetId": childTarget, "type": "frame"}}}) != nil {
						return
					}
				}
			case "Runtime.enable":
				if outer.Params.Target == childTarget {
					if event(childTarget, "Runtime.executionContextCreated", map[string]any{"context": map[string]any{"id": contextID, "frameId": "exact-child-frame", "type": "normal"}}) != nil {
						return
					}
				}
			case "DOM.getDocument":
				owner := map[string]any{"nodeId": 40, "nodeName": "IFRAME"}
				if remote {
					owner["contentFrameId"] = "exact-child-frame"
				} else {
					owner["contentDocument"] = map[string]any{"nodeId": 50, "frameId": "exact-child-frame"}
				}
				result = map[string]any{"root": map[string]any{"nodeId": 1, "children": []any{owner}}}
			case "DOM.requestNode":
				if inner.Params["objectId"] != "retained-owner" {
					return
				}
				result = map[string]any{"nodeId": 40}
			case "Runtime.evaluate":
				if outer.Params.Target != childTarget || inner.Params["contextId"] != float64(contextID) {
					return
				}
				result = map[string]any{"result": map[string]any{"objectId": "exact-child-document"}}
			case "Page.getResourceTree":
				if replace.Load() {
					if event("owned-page", "Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "exact-child-frame"}}) != nil {
						return
					}
					contextID++
					if event(childTarget, "Runtime.executionContextCreated", map[string]any{"context": map[string]any{"id": contextID, "frameId": "exact-child-frame", "type": "normal"}}) != nil {
						return
					}
				}
			case "Runtime.callFunctionOn":
				if outer.Params.Target != childTarget || inner.Params["objectId"] != "exact-child-document" {
					return
				}
				mutations.Add(1)
				if loseReply {
					return
				}
				result = map[string]any{"result": map[string]any{"value": map[string]any{"phase": "completed"}}}
			default:
				return
			}
			if send(map[string]any{"id": outer.ID, "result": map[string]any{}}) != nil {
				return
			}
			reply, _ := json.Marshal(map[string]any{"id": inner.ID, "result": result})
			if send(map[string]any{"method": "Target.dispatchMessageFromTarget", "params": map[string]any{"targetId": outer.Params.Target, "message": string(reply)}}) != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("protocol producer did not exit")
		}
	})
	return p, mutations, replace
}

func TestWebKitFramesUseOwningNodeAndNormalExecutionContext(t *testing.T) {
	for _, remote := range []bool{false, true} {
		t.Run(map[bool]string{false: "page-renderer", true: "frame-renderer"}[remote], func(t *testing.T) {
			p, calls, replace := webKitFrameProtocol(t, remote, false)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			frame, err := p.FrameDocument(ctx, "retained-owner")
			if err != nil {
				t.Fatal(err)
			}
			if frame.FrameID != "exact-child-frame" || frame.ContextID != "41" || frame.ObjectID != "exact-child-document" {
				t.Fatal(frame)
			}
			if err := p.ValidateFrame(ctx, "retained-owner", frame); err != nil {
				t.Fatal(err)
			}
			if _, err := frame.Page.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": frame.ObjectID}, true); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 {
				t.Fatal("frame input was not sent exactly once", calls.Load())
			}
			replace.Store(true)
			if _, err := p.Call(ctx, "Page.getResourceTree", nil, false); err != nil {
				t.Fatal(err)
			}
			if err := p.ValidateFrame(ctx, "retained-owner", frame); err == nil {
				t.Fatal("retained context accepted a replacement document")
			}
		})
	}
}
func TestWebKitCrossFrameLostReplyIsUnknownAndNeverResent(t *testing.T) {
	p, calls, _ := webKitFrameProtocol(t, true, true)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	frame, err := p.FrameDocument(ctx, "retained-owner")
	if err != nil {
		t.Fatal(err)
	}
	_, err = frame.Page.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": frame.ObjectID}, true)
	if err == nil || !WasSent(err) {
		t.Fatal("lost dispatched frame reply was not unknown", err)
	}
	_, err = frame.Page.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": frame.ObjectID}, true)
	if err == nil || WasSent(err) || calls.Load() != 1 {
		t.Fatal("closed frame transport resent mutation", calls.Load(), err)
	}
}
