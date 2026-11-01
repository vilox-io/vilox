package webview

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type frameCallObserver struct {
	Page
	after func(string, bool)
}

func (p frameCallObserver) Call(ctx context.Context, method string, params map[string]any, mutation bool) (json.RawMessage, error) {
	raw, err := p.Page.Call(ctx, method, params, mutation)
	if err == nil && p.after != nil {
		function, _ := params["functionDeclaration"].(string)
		p.after(function, mutation)
	}
	return raw, err
}

func TestCanvasThenInlineShadowInputUsesTargetHitPath(t *testing.T) {
	for _, display := range []string{"inline", "contents"} {
		t.Run(display, func(t *testing.T) {
			base, pageURL := chromeDocumentFixture(t, `<!doctype html><style>body{margin:16px;width:338px}lab-counter{display:`+display+`}</style>
<div style="height:1500px"></div><canvas id="canvas" width="192" height="120"></canvas><p id="canvas-result">0</p>
<lab-counter id="shadow"></lab-counter>
<script>
let taps=0;document.querySelector('#canvas').onclick=()=>document.querySelector('#canvas-result').textContent=String(++taps);
customElements.define('lab-counter',class extends HTMLElement{constructor(){super();const root=this.attachShadow({mode:'open'});root.innerHTML='<button data-testid="button">Shadow button</button><p data-testid="result">0</p>';let n=0;root.querySelector('button').onclick=()=>root.querySelector('p').textContent=String(++n);}});
</script>`)
			m, db, scope, device, anchor, _ := managerFixture(t)
			m.adapters[device.Platform] = &liveCDPAdapter{base: base, app: scope.App}
			parent, err := m.Bind(context.Background(), scope, device, anchor, BindRequest{URL: pageURL})
			if err != nil {
				t.Fatal(err)
			}
			canvas := Selector{Steps: []SelectorStep{{Kind: "css", Value: "#canvas"}}}
			inspection := currentInspection(t, m, scope, device, anchor, parent, canvas)
			if inspection.Elements[0].Visible {
				t.Fatal("fixture canvas starts below viewport")
			}
			if got := liveAction(t, m, db, scope, &device, &anchor, inspection, canvas, "web.scroll", nil); got.Outcome != "native_settled_ok" {
				t.Fatal(got)
			}
			inspection = currentInspection(t, m, scope, device, anchor, parent, canvas)
			if got := liveAction(t, m, db, scope, &device, &anchor, inspection, canvas, "web.click", nil); got.Outcome != "native_settled_ok" {
				t.Fatal(got)
			}
			result := Selector{Steps: []SelectorStep{{Kind: "css", Value: "#canvas-result"}}}
			if got := currentInspection(t, m, scope, device, anchor, parent, result).Elements[0].Text; got != "1" {
				t.Fatal("canvas was not clicked exactly once", got)
			}
			shadow, err := m.Bind(context.Background(), scope, device, anchor, BindRequest{URL: pageURL, ParentContextID: parent.ContextID, RootPath: []Root{{Kind: "shadow", Selector: "#shadow"}}})
			if err != nil {
				t.Fatal(err)
			}
			button := testID("button")
			inspection = currentInspection(t, m, scope, device, anchor, shadow, button)
			if got := liveAction(t, m, db, scope, &device, &anchor, inspection, button, "web.scroll", nil); got.Outcome != "native_settled_ok" {
				t.Fatal(got)
			}
			inspection = currentInspection(t, m, scope, device, anchor, shadow, button)
			if !inspection.Elements[0].Visible {
				t.Fatal("visible shadow button rejected by host geometry", inspection)
			}
			if got := liveAction(t, m, db, scope, &device, &anchor, inspection, button, "web.click", nil); got.Outcome != "native_settled_ok" {
				t.Fatal(got)
			}
			if got := currentInspection(t, m, scope, device, anchor, shadow, testID("result")).Elements[0].Text; got != "1" {
				t.Fatal("shadow was not clicked exactly once", got)
			}
			entry, _ := m.entry(scope, device, parent.ContextID)
			for _, inside := range []bool{false, true} {
				parentExpression := "document.body"
				if inside {
					parentExpression = "document.querySelector('#shadow').shadowRoot"
				}
				expression := `(()=>{const target=document.querySelector('#shadow').shadowRoot.querySelector('button'),box=target.getBoundingClientRect(),cover=document.createElement('div');cover.id='cover';Object.assign(cover.style,{position:'fixed',left:box.x+'px',top:box.y+'px',width:box.width+'px',height:box.height+'px',background:'red',zIndex:'9999'});` + parentExpression + `.append(cover)})()`
				if _, err := entry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true}, false); err != nil {
					t.Fatal(err)
				}
				capture := currentInspection(t, m, scope, device, anchor, shadow, button)
				if got := liveAction(t, m, db, scope, &device, &anchor, capture, button, "web.click", nil); got.Outcome != "rejected_before_effect" {
					t.Fatal("overlay allowed shadow input", inside, got)
				}
				if got := currentInspection(t, m, scope, device, anchor, shadow, testID("result")).Elements[0].Text; got != "1" {
					t.Fatal("covered shadow handler ran", inside, got)
				}
				if _, err := entry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": parentExpression + `.querySelector('#cover').remove()`, "returnByValue": true}, false); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestProtocolFrameBindingUsesExactOwnerAcrossOriginsAndRejectsNavigation(t *testing.T) {
	childHTML := `<!doctype html><button data-testid="action" onclick="document.querySelector('[data-testid=result]').textContent=String(++window.taps)">Frame action</button><p data-testid="result">0</p><div id="shadow"></div><script>window.taps=0;document.querySelector('#shadow').attachShadow({mode:'open'}).innerHTML='<button data-testid="nested" onclick="this.textContent=\'Nested done\'">Nested</button>';</script>`
	crossServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, childHTML)
	}))
	t.Cleanup(crossServer.Close)
	// localhost and 127.0.0.1 are different sites: Chromium puts this child in
	// its own renderer/session. A different port alone only proves cross-origin.
	crossURL := strings.Replace(crossServer.URL, "127.0.0.1", "localhost", 1) + "/child"
	ready := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/ready":
			once.Do(func() { close(ready) })
		case "/same":
			_, _ = io.WriteString(w, childHTML)
		default:
			_, _ = io.WriteString(w, `<!doctype html><style>iframe{display:block;width:350px;height:130px;margin-top:1800px}</style><iframe id="same" src="/same"></iframe><iframe id="cross" onload="this.dataset.loaded='yes'" src="`+crossURL+`"></iframe><iframe id="other" src="`+crossURL+`"></iframe><script>addEventListener('load',()=>fetch('/ready'),{once:true})</script>`)
		}
	}))
	t.Cleanup(server.Close)
	pageURL := server.URL + "/"
	base := chromeFixture(t, pageURL)
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("frame fixture did not load")
	}
	m, db, scope, device, anchor, _ := managerFixture(t)
	m.adapters[device.Platform] = &liveCDPAdapter{base: base, app: scope.App}
	parent, err := m.Bind(context.Background(), scope, device, anchor, BindRequest{URL: pageURL})
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := m.entry(scope, device, parent.ContextID)
	raw, err := entry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": "document.querySelector('#cross').contentDocument === null", "returnByValue": true}, false)
	var inaccessible bool
	if err != nil || remoteValue(raw, &inaccessible) != nil || !inaccessible {
		t.Fatal("fixture did not enforce same-origin policy", string(raw), err)
	}
	var cross Binding
	if _, err := m.Bind(context.Background(), scope, device, anchor, BindRequest{URL: pageURL, ParentContextID: parent.ContextID, RootPath: []Root{{Kind: "frame", Selector: "#cross", ExpectedURL: server.URL + "/child"}}}); err == nil {
		t.Fatal("wrong expected frame URL was accepted")
	}
	for _, f := range []struct{ id, url string }{{"same", server.URL + "/same"}, {"cross", crossURL}} {
		child, err := m.Bind(context.Background(), scope, device, anchor, BindRequest{URL: pageURL, ParentContextID: parent.ContextID, RootPath: []Root{{Kind: "frame", Selector: "#" + f.id, ExpectedURL: f.url}}})
		if err != nil {
			t.Fatal(f.id, err)
		}
		if child.DocumentID == parent.DocumentID {
			t.Fatal("frame reused top-document identity")
		}
		selector := testID("action")
		inspection := currentInspection(t, m, scope, device, anchor, child, selector)
		if inspection.Elements[0].Visible {
			t.Fatal("frame read silently scrolled an offscreen owner")
		}
		if receipt := liveAction(t, m, db, scope, &device, &anchor, inspection, selector, "web.scroll", nil); receipt.Outcome != "native_settled_ok" {
			t.Fatal(f.id, receipt)
		}
		inspection = currentInspection(t, m, scope, device, anchor, child, selector)
		if !inspection.Elements[0].Visible {
			t.Fatal("frame scroll did not expose target", f.id, inspection)
		}
		if receipt := liveAction(t, m, db, scope, &device, &anchor, inspection, selector, "web.click", nil); receipt.Outcome != "native_settled_ok" {
			t.Fatal(f.id, receipt)
		}
		if got := currentInspection(t, m, scope, device, anchor, child, testID("result")).Elements[0].Text; got != "1" {
			t.Fatal("frame click not exactly once", f.id, got)
		}
		if f.id == "cross" {
			cross = child
			bound, _ := m.entry(scope, device, child.ContextID)
			if len(bound.frames) != 1 || bound.frames[0].child.SessionID == "" {
				t.Fatal("cross-site fixture did not bind a separate renderer session")
			}
			box, _ := json.Marshal(inspection.Elements[0].Bounds)
			expression := `(()=>{const b=` + string(box) + `,f=document.querySelector('#cross'),r=f.getBoundingClientRect(),e=document.createElement('div');e.id='outer-cover';Object.assign(e.style,{position:'fixed',left:(r.x+f.clientLeft+b.x)+'px',top:(r.y+f.clientTop+b.y)+'px',width:b.width+'px',height:b.height+'px',background:'red',zIndex:'9999'});document.body.append(e)})()`
			if _, err := entry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true}, false); err != nil {
				t.Fatal(err)
			}
			covered := currentInspection(t, m, scope, device, anchor, child, selector)
			if got := liveAction(t, m, db, scope, &device, &anchor, covered, selector, "web.click", nil); got.Outcome != "rejected_before_effect" {
				t.Fatal("outer overlay allowed cross-renderer input", got)
			}
			if got := currentInspection(t, m, scope, device, anchor, child, testID("result")).Elements[0].Text; got != "1" {
				t.Fatal("occluded cross-frame handler ran", got)
			}
			if _, err := entry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": "document.querySelector('#outer-cover').remove()", "returnByValue": true}, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	other, err := m.Bind(context.Background(), scope, device, anchor, BindRequest{URL: pageURL, ParentContextID: parent.ContextID, RootPath: []Root{{Kind: "frame", Selector: "#other", ExpectedURL: crossURL}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := currentInspection(t, m, scope, device, anchor, other, testID("result")).Elements[0].Text; got != "0" {
		t.Fatal("URL-identical sibling received another frame's input", got)
	}
	shadow, err := m.Bind(context.Background(), scope, device, anchor, BindRequest{URL: pageURL, ParentContextID: cross.ContextID, RootPath: append(append([]Root{}, cross.RootPath...), Root{Kind: "shadow", Selector: "#shadow"})})
	if err != nil {
		t.Fatal(err)
	}
	if receipt := liveAction(t, m, db, scope, &device, &anchor, currentInspection(t, m, scope, device, anchor, shadow, testID("nested")), testID("nested"), "web.click", nil); receipt.Outcome != "native_settled_ok" {
		t.Fatal(receipt)
	}
	if got := currentInspection(t, m, scope, device, anchor, shadow, testID("nested")).Elements[0].Text; got != "Nested done" {
		t.Fatal(got)
	}
	// Navigate the exact owner to the same URL. A matching URL is not a matching
	// execution context/document, so the retained capture must be rejected.
	old := currentInspection(t, m, scope, device, anchor, cross, testID("action"))
	encoded, _ := json.Marshal(crossURL)
	if _, err := entry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": "delete document.querySelector('#cross').dataset.loaded;document.querySelector('#cross').src=" + string(encoded), "returnByValue": true}, false); err != nil {
		t.Fatal(err)
	}
	// Wait only for this fixture's protocol context event; never retry an input.
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err = m.Inspect(context.Background(), scope, device, anchor, InspectRequest{ContextID: cross.ContextID, Selector: testID("result")})
		if err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("old frame binding survived navigation")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if receipt := liveAction(t, m, db, scope, &device, &anchor, old, testID("action"), "web.click", nil); receipt.Outcome != "rejected_before_effect" {
		t.Fatal("stale frame capture dispatched", receipt)
	}
	if _, err := m.Inspect(context.Background(), scope, device, anchor, InspectRequest{ContextID: shadow.ContextID, Selector: testID("nested")}); err == nil {
		t.Fatal("descendant shadow binding survived frame replacement")
	}
	for {
		raw, err := entry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": "document.querySelector('#cross').dataset.loaded === 'yes'", "returnByValue": true}, false)
		var loaded bool
		if err != nil || remoteValue(raw, &loaded) != nil {
			t.Fatal(string(raw), err)
		}
		if loaded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fixture reload did not complete")
		}
		time.Sleep(10 * time.Millisecond)
	}
	fresh, err := m.Bind(context.Background(), scope, device, anchor, BindRequest{URL: pageURL, ParentContextID: parent.ContextID, RootPath: cross.RootPath})
	if err != nil {
		t.Fatal(err)
	}
	if fresh.DocumentID == cross.DocumentID {
		t.Fatal("same-URL reload reused opaque document identity")
	}
	old = currentInspection(t, m, scope, device, anchor, fresh, testID("action"))
	if _, err := entry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": "document.querySelector('#cross').replaceWith(document.querySelector('#cross').cloneNode(true))", "returnByValue": true}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Inspect(context.Background(), scope, device, anchor, InspectRequest{ContextID: fresh.ContextID, Selector: testID("result")}); err == nil {
		t.Fatal("equal-URL replacement owner reused old frame binding")
	}
	if got := liveAction(t, m, db, scope, &device, &anchor, old, testID("action"), "web.click", nil); got.Outcome != "rejected_before_effect" {
		t.Fatal("replacement iframe received an old capture", got)
	}
	// Cancelling after an ancestor scroll has completed cannot turn that input
	// into "not dispatched", nor dispatch a later child scroll/activation.
	otherCapture := currentInspection(t, m, scope, device, anchor, other, testID("action"))
	bound, _ := m.entry(scope, device, other.ContextID)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	parentSends, childSends := 0, 0
	bound.frames[0].page = frameCallObserver{Page: bound.frames[0].page, after: func(function string, mutation bool) {
		if mutation {
			parentSends++
			if function == frameScrollFunction {
				cancel()
			}
		}
	}}
	bound.page = frameCallObserver{Page: bound.page, after: func(_ string, mutation bool) {
		if mutation {
			childSends++
		}
	}}
	inputID := store.ID("frame-scroll")
	device.ActiveInputID = inputID
	command := contracts.NativeCommand{RequestID: inputID, SessionID: device.SessionID, Operation: "web.scroll", Params: map[string]any{"app": scope.App, "contextId": other.ContextID, "captureId": otherCapture.CaptureID, "selector": testID("action")}}
	input := contracts.NativeInput{InputID: inputID, PayloadHash: inputID, OwnerID: scope.OwnerID, DeviceID: device.DeviceID, Operation: "web.scroll", CertaintyMode: "verified_tool_receipt", StudioState: "dispatching", Settlement: "unknown_maybe_dispatched"}
	if err := db.Put(context.Background(), "device", device.DeviceID, "", device); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(context.Background(), "input", inputID, scope.WorkspaceID, input); err != nil {
		t.Fatal(err)
	}
	receipt, err := m.Execute(ctx, device, command, anchor)
	if err == nil || !WasSent(err) || receipt.Outcome != "" || parentSends != 1 || childSends != 0 {
		t.Fatal("partial frame scroll lost uncertainty or sent follow-up", receipt, err, parentSends, childSends)
	}
}

func TestBundledFileHybridKeepsSOPAndUsesHTTPFrameContext(t *testing.T) {
	// Exercise the actual Lab HTML bytes, including the inline custom element
	// which exposed the host-center bug. The browser/HTTP origin are isolated
	// fixtures; this does not claim native App or device acceptance.
	html, err := os.ReadFile("../../../lab/app/web/hybrid.html")
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ready" {
			once.Do(func() { close(ready) })
			return
		}
		if r.URL.Path != "/web/frame" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<button id="lab-frame-button" onclick="document.querySelector('#lab-frame-result').textContent='Frame clicks: '+(++window.n)">Frame button</button><p id="lab-frame-result">Frame clicks: 0</p><script>window.n=0</script>`)
	}))
	t.Cleanup(server.Close)
	readyURL, _ := json.Marshal(server.URL + "/ready")
	path := filepath.Join(t.TempDir(), "hybrid.html")
	if err := os.WriteFile(path, append(html, []byte(`<script>addEventListener('load',()=>fetch(`+string(readyURL)+`,{mode:'no-cors'}),{once:true})</script>`)...), 0600); err != nil {
		t.Fatal(err)
	}
	pageURL := (&url.URL{Scheme: "file", Path: path, RawQuery: url.Values{"from": {"native"}, "server": {server.URL}}.Encode()}).String()
	base := chromeFixture(t, pageURL)
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("bundled fixture did not load")
	}
	m, db, s, d, anchor, _ := managerFixture(t)
	m.adapters[d.Platform] = &liveCDPAdapter{base: base, app: s.App}
	parent, err := m.Bind(context.Background(), s, d, anchor, BindRequest{URL: pageURL})
	if err != nil {
		t.Fatal(err)
	}
	css := func(value string) Selector { return Selector{Steps: []SelectorStep{{Kind: "css", Value: value}}} }
	click := func(binding Binding, selector Selector) {
		t.Helper()
		snapshot := currentInspection(t, m, s, d, anchor, binding, selector)
		if !snapshot.Elements[0].Visible {
			if got := liveAction(t, m, db, s, &d, &anchor, snapshot, selector, "web.scroll", nil); got.Outcome != "native_settled_ok" {
				t.Fatal(got)
			}
			snapshot = currentInspection(t, m, s, d, anchor, binding, selector)
		}
		if got := liveAction(t, m, db, s, &d, &anchor, snapshot, selector, "web.click", nil); got.Outcome != "native_settled_ok" {
			t.Fatal(got)
		}
	}
	click(parent, css("#lab-web-canvas"))
	if got := currentInspection(t, m, s, d, anchor, parent, css("#lab-web-canvas-result")).Elements[0].Text; got != "Canvas taps: 1" {
		t.Fatal(got)
	}
	shadow, err := m.Bind(context.Background(), s, d, anchor, BindRequest{URL: pageURL, ParentContextID: parent.ContextID, RootPath: []Root{{Kind: "shadow", Selector: "#lab-web-shadow"}}})
	if err != nil {
		t.Fatal(err)
	}
	click(shadow, css("#lab-shadow-button"))
	if got := currentInspection(t, m, s, d, anchor, shadow, css("#lab-shadow-result")).Elements[0].Text; got != "Shadow taps: 1" {
		t.Fatal(got)
	}
	entry, _ := m.entry(s, d, parent.ContextID)
	raw, err := entry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": "document.querySelector('#lab-web-frame').contentDocument === null", "returnByValue": true}, false)
	var inaccessible bool
	if err != nil || remoteValue(raw, &inaccessible) != nil || !inaccessible {
		t.Fatal("file parent was granted cross-origin DOM access", string(raw), err)
	}
	frame, err := m.Bind(context.Background(), s, d, anchor, BindRequest{URL: pageURL, ParentContextID: parent.ContextID, RootPath: []Root{{Kind: "frame", Selector: "#lab-web-frame", ExpectedURL: server.URL + "/web/frame"}}})
	if err != nil {
		t.Fatal(err)
	}
	click(frame, css("#lab-frame-button"))
	if got := currentInspection(t, m, s, d, anchor, frame, css("#lab-frame-result")).Elements[0].Text; got != "Frame clicks: 1" {
		t.Fatal(got)
	}
}
