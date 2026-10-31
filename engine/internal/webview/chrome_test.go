package webview

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// This uses a new headless browser profile and a local-only test page. It
// exercises the actual debugger protocol and DOM, not a physical device.
func chromeFixture(t *testing.T, url string) string {
	t.Helper()
	binary := ""
	for _, candidate := range []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "chromium", "chromium-browser", "google-chrome"} {
		if path, err := exec.LookPath(candidate); err == nil {
			binary = path
			break
		}
	}
	if binary == "" {
		t.Skip("local Chromium executable unavailable; protocol and DOM integration not verified")
	}
	profile := t.TempDir()
	command := exec.Command(binary, "--headless=new", "--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0", "--user-data-dir="+profile, "--no-first-run", "--disable-sync", "--disable-background-networking", "--disable-default-apps", "--window-size=900,1000", url)
	command.Stdout = io.Discard
	command.Stderr = io.Discard
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() { waitErr = command.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = command.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = command.Process.Kill()
			<-done
		}
	})
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(filepath.Join(profile, "DevToolsActivePort"))
		if err == nil {
			parts := strings.Split(strings.TrimSpace(string(raw)), "\n")
			if len(parts) == 2 {
				port, err := strconv.Atoi(parts[0])
				if err == nil && port > 0 && port < 65536 {
					return "http://127.0.0.1:" + parts[0]
				}
			}
		}
		select {
		case <-done:
			t.Fatalf("isolated browser exited before debugger ready: %v", waitErr)
		default:
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("isolated browser debugger did not become ready")
	return ""
}

type liveCDPAdapter struct {
	base    string
	app     string
	browser Browser
	verify  func()
}

func (a *liveCDPAdapter) Open(_ context.Context, _ contracts.Device, app string, _ Options, _ Resources) (Browser, error) {
	if app != a.app {
		return nil, errors.New("test App differs")
	}
	browser, err := NewCDPBrowser(a.base, app, func(context.Context) (Owner, error) {
		if a.verify != nil {
			a.verify()
		}
		return Owner{App: app, ProcessID: "isolated-browser", ProcessStart: "test-process", Proof: "explicit-protocol-test-double"}, nil
	}, func(context.Context) error { return nil })
	a.browser = browser
	return browser, err
}

func TestDOMInputRevalidatesLiveStateAcrossSlowDebuggerReads(t *testing.T) {
	ready := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fixture-ready" {
			ready <- struct{}{}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<button data-testid="action" onclick="this.textContent='Done'">Action</button><script>addEventListener('load',()=>fetch('/fixture-ready'),{once:true});</script>`)
	}))
	defer server.Close()
	url := server.URL + "/"
	m, db, s, d, anchor, _ := managerFixture(t)
	adapter := &liveCDPAdapter{base: chromeFixture(t, url), app: s.App}
	m.adapters[d.Platform] = adapter
	// DevToolsActivePort proves debugger availability, not that the initial
	// navigation has committed. Test slow reads on this loaded document; an
	// initial about:blank context may otherwise disappear between Bind calls.
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("isolated fixture page did not finish loading")
	}
	binding, err := m.Bind(context.Background(), s, d, anchor, BindRequest{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	// Real debugger latency crosses the former five-second cutoff both while
	// publishing the inspection and while checking its owner before input.
	// Actual node/document/state checks must decide whether input is valid.
	verifications := 0
	adapter.verify = func() {
		verifications++
		if verifications == 2 {
			<-time.After(5100 * time.Millisecond)
		}
	}
	selector := testID("action")
	inspection := currentInspection(t, m, s, d, anchor, binding, selector)
	adapter.verify = func() { <-time.After(5100 * time.Millisecond) }
	if receipt := liveAction(t, m, db, s, &d, &anchor, inspection, selector, "web.click", nil); receipt.Outcome != "native_settled_ok" {
		t.Fatal("unchanged live target was rejected because debugger reads took time", receipt)
	}
	adapter.verify = nil
	if result := currentInspection(t, m, s, d, anchor, binding, selector); result.Elements[0].Text != "Done" {
		t.Fatal("DOM action did not execute", result)
	}
	inspection = currentInspection(t, m, s, d, anchor, binding, selector)
	entry, err := m.entry(s, d, binding.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	adapter.verify = func() {
		if _, err := entry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": `document.querySelector('[data-testid="action"]').disabled=true`, "returnByValue": true}, false); err != nil {
			t.Fatal(err)
		}
	}
	if receipt := liveAction(t, m, db, s, &d, &anchor, inspection, selector, "web.click", nil); receipt.Outcome != "rejected_before_effect" {
		t.Fatal("state changed during owner verification but target received input", receipt)
	}
	adapter.verify = nil
}

func currentInspection(t *testing.T, m *Manager, s Scope, d contracts.Device, obs NativeAnchor, binding Binding, selector Selector) Inspection {
	t.Helper()
	inspection, err := m.Inspect(context.Background(), s, d, obs, InspectRequest{ContextID: binding.ContextID, Selector: selector})
	if err != nil {
		t.Fatal(err)
	}
	return inspection
}
func testID(value string) Selector {
	return Selector{Steps: []SelectorStep{{Kind: "testId", Value: value}}}
}
func liveAction(t *testing.T, m *Manager, db *store.Store, s Scope, d *contracts.Device, obs *NativeAnchor, inspection Inspection, selector Selector, operation string, value *string) contracts.Receipt {
	t.Helper()
	ctx := context.Background()
	id := store.ID("web-input")
	d.ActiveInputID = id
	params := map[string]any{"app": s.App, "contextId": inspection.Binding.ContextID, "captureId": inspection.CaptureID, "selector": selector}
	if value != nil {
		params["text"] = *value
	}
	command := contracts.NativeCommand{RequestID: id, SessionID: d.SessionID, Operation: operation, Params: params}
	input := contracts.NativeInput{InputID: id, PayloadHash: id, OwnerID: s.OwnerID, DeviceID: d.DeviceID, Operation: operation, CertaintyMode: "verified_tool_receipt", StudioState: "dispatching", Settlement: "unknown_maybe_dispatched"}
	if err := db.Put(ctx, "device", d.DeviceID, "", *d); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "input", id, s.WorkspaceID, input); err != nil {
		t.Fatal(err)
	}
	receipt, err := m.Execute(ctx, *d, command, *obs)
	if err != nil {
		t.Fatal(err)
	}
	input.Receipt = receipt
	input.Settlement = map[string]string{"native_settled_ok": "settled_ok", "rejected_before_effect": "rejected_before_effect"}[receipt.Outcome]
	if err := db.Put(ctx, "input", id, s.WorkspaceID, input); err != nil {
		t.Fatal(err)
	}
	d.ActiveInputID = ""
	if err := db.Put(ctx, "device", d.DeviceID, "", *d); err != nil {
		t.Fatal(err)
	}
	obs.AnchorID = store.ID("obs")
	obs.InputStateHash = store.ID("state")
	return receipt
}

func TestHybridRunsAgainstRealChromiumAndRejectsReplacedNodesAndDocuments(t *testing.T) {
	pageHTML := `<!doctype html><html><body>
<label>Name <input data-testid="web-name"></label><button data-testid="web-submit">Submit</button><p data-testid="web-result">Submitted: </p>
<fieldset disabled><input data-testid="web-disabled"></fieldset><div aria-disabled="true"><button data-testid="web-aria-disabled">Unavailable</button></div>
<input type="password" value="fixture-password" data-testid="web-password">
<iframe id="frame" srcdoc="<button data-testid='frame-button' onclick='this.textContent=\"Frame done\"'>Frame action</button>"></iframe>
<div id="shadow"></div><button data-testid="web-navigate">Change URL</button><button data-testid="replace-target">Replace target</button>
<script>
document.querySelector('[data-testid="web-submit"]').onclick=()=>document.querySelector('[data-testid="web-result"]').textContent='Submitted: '+document.querySelector('[data-testid="web-name"]').value;
const shadow=document.querySelector('#shadow').attachShadow({mode:'open'});shadow.innerHTML='<button data-testid="shadow-button">Shadow action</button>';shadow.querySelector('button').onclick=e=>e.target.textContent='Shadow done';
document.querySelector('[data-testid="web-navigate"]').onclick=()=>location.hash='changed';
</script></body></html>`
	// srcdoc is HTML-escaped rather than relying on JavaScript escapes in HTML.
	pageHTML = strings.ReplaceAll(pageHTML, `\"Frame done\"`, `&quot;Frame done&quot;`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(pageHTML))
	}))
	defer server.Close()
	pageURL := server.URL + "/"
	base := chromeFixture(t, pageURL)
	m, db, s, d, obs, _ := managerFixture(t)
	adapter := &liveCDPAdapter{base: base, app: s.App}
	m.adapters[d.Platform] = adapter
	var binding Binding
	var err error
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		binding, err = m.Bind(context.Background(), s, d, obs, BindRequest{URL: pageURL})
		if err == nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	nameSelector := testID("web-name")
	name := currentInspection(t, m, s, d, obs, binding, nameSelector)
	value := "Vilox"
	if receipt := liveAction(t, m, db, s, &d, &obs, name, nameSelector, "web.fill", &value); receipt.Outcome != "native_settled_ok" {
		t.Fatal(receipt)
	}
	name = currentInspection(t, m, s, d, obs, binding, nameSelector)
	if len(name.Elements) != 1 || name.Elements[0].Value == nil || *name.Elements[0].Value != "Vilox" {
		t.Fatal(name)
	}
	for _, id := range []string{"web-disabled", "web-aria-disabled"} {
		selector := testID(id)
		inspection := currentInspection(t, m, s, d, obs, binding, selector)
		if inspection.Elements[0].Enabled {
			t.Fatal("disabled target reported enabled", inspection)
		}
		if receipt := liveAction(t, m, db, s, &d, &obs, inspection, selector, "web.click", nil); receipt.Outcome != "rejected_before_effect" {
			t.Fatal("protected target accepted", receipt)
		}
	}

	passwordSelector := testID("web-password")
	password := currentInspection(t, m, s, d, obs, binding, passwordSelector)
	if len(password.Elements) != 1 || password.Elements[0].Value == nil || *password.Elements[0].Value != "fixture-password" || !password.Elements[0].ValueAvailable || !password.Elements[0].Editable {
		t.Fatal("DOM password value was altered", password)
	}
	passwordValue := "original-password"
	if receipt := liveAction(t, m, db, s, &d, &obs, password, passwordSelector, "web.fill", &passwordValue); receipt.Outcome != "native_settled_ok" {
		t.Fatal(receipt)
	}
	password = currentInspection(t, m, s, d, obs, binding, passwordSelector)
	if password.Elements[0].Value == nil || *password.Elements[0].Value != passwordValue {
		t.Fatal("DOM password input was altered", password)
	}

	submit := testID("web-submit")
	if receipt := liveAction(t, m, db, s, &d, &obs, currentInspection(t, m, s, d, obs, binding, submit), submit, "web.click", nil); receipt.Outcome != "native_settled_ok" {
		t.Fatal(receipt)
	}
	result := currentInspection(t, m, s, d, obs, binding, testID("web-result"))
	if result.Elements[0].Text != "Submitted: Vilox" {
		t.Fatal(result)
	}
	for _, root := range []struct {
		step         Root
		id, expected string
	}{{Root{Kind: "frame", Selector: "#frame", ExpectedURL: "about:srcdoc"}, "frame-button", "Frame done"}, {Root{Kind: "shadow", Selector: "#shadow"}, "shadow-button", "Shadow done"}} {
		child, err := m.Bind(context.Background(), s, d, obs, BindRequest{URL: pageURL, ParentContextID: binding.ContextID, RootPath: []Root{root.step}})
		if err != nil {
			t.Fatal(err)
		}
		selector := testID(root.id)
		if root.step.Kind == "frame" {
			parent, _ := m.entry(s, d, binding.ContextID)
			_, err := parent.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": `(()=>{const frame=document.querySelector('#frame'),f=frame.getBoundingClientRect(),b=frame.contentDocument.querySelector('button').getBoundingClientRect();const cover=document.createElement('div');cover.id='test-frame-cover';Object.assign(cover.style,{position:'fixed',left:(f.x+frame.clientLeft+b.x+b.width/2-5)+'px',top:(f.y+frame.clientTop+b.y+b.height/2-5)+'px',width:'10px',height:'10px',zIndex:'9999'});document.body.append(cover);})()`, "returnByValue": true}, false)
			if err != nil {
				t.Fatal(err)
			}
			covered := currentInspection(t, m, s, d, obs, child, selector)
			if receipt := liveAction(t, m, db, s, &d, &obs, covered, selector, "web.click", nil); receipt.Outcome != "rejected_before_effect" {
				t.Fatal("outer-document overlay did not block iframe input", receipt)
			}
			if _, err := parent.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": `document.querySelector('#test-frame-cover').remove()`, "returnByValue": true}, false); err != nil {
				t.Fatal(err)
			}
		}
		inspection := currentInspection(t, m, s, d, obs, child, selector)
		if receipt := liveAction(t, m, db, s, &d, &obs, inspection, selector, "web.click", nil); receipt.Outcome != "native_settled_ok" {
			t.Fatal(receipt)
		}
		if inspection := currentInspection(t, m, s, d, obs, child, selector); inspection.Elements[0].Text != root.expected {
			t.Fatal(inspection)
		}
	}
	replaceSelector := testID("replace-target")
	capture := currentInspection(t, m, s, d, obs, binding, replaceSelector)
	entry, _ := m.entry(s, d, binding.ContextID)
	// Controlled fault injection through this test's own debugger session.
	_, err = entry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": `(()=>{const e=document.querySelector('[data-testid="replace-target"]');e.replaceWith(e.cloneNode(true));})()`, "returnByValue": true}, false)
	if err != nil {
		t.Fatal(err)
	}
	if receipt := liveAction(t, m, db, s, &d, &obs, capture, replaceSelector, "web.click", nil); receipt.Outcome != "rejected_before_effect" {
		t.Fatal("equal-looking replacement received input", receipt)
	}
	navigate := testID("web-navigate")
	if receipt := liveAction(t, m, db, s, &d, &obs, currentInspection(t, m, s, d, obs, binding, navigate), navigate, "web.click", nil); receipt.Outcome != "native_settled_ok" {
		t.Fatal(receipt)
	}
	if _, err := m.Inspect(context.Background(), s, d, obs, InspectRequest{ContextID: binding.ContextID, Selector: testID("web-result")}); err == nil {
		t.Fatal("old URL binding silently followed navigation")
	}
	changed, err := m.Bind(context.Background(), s, d, obs, BindRequest{URL: pageURL + "#changed"})
	if err != nil {
		t.Fatal(err)
	}
	if inspection := currentInspection(t, m, s, d, obs, changed, testID("web-result")); inspection.Elements[0].Text != "Submitted: Vilox" {
		t.Fatal(inspection)
	}
	changedEntry, _ := m.entry(s, d, changed.ContextID)
	_, err = changedEntry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": "location.reload()", "returnByValue": true}, false)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := m.Inspect(context.Background(), s, d, obs, InspectRequest{ContextID: changed.ContextID, Selector: testID("web-name")}); err == nil {
		t.Fatal("retained Document binding silently followed reload")
	}
	closures, err := m.CloseOwner(context.Background(), s.WorkspaceID, s.OwnerID)
	if err != nil {
		t.Fatal(closures, err)
	}
	for _, closure := range closures {
		if closure.Status != "closed" {
			t.Fatal(closures)
		}
	}
	if len(closures) == 0 {
		t.Fatal("browser ownership had no durable closure")
	}
	var record map[string]any
	rows, err := db.List(context.Background(), "webview_input_receipt", s.WorkspaceID)
	if err != nil || len(rows) == 0 {
		t.Fatal(err)
	}
	if json.Unmarshal(rows[0], &record) != nil || record["evidenceId"] == "" {
		t.Fatal(string(rows[0]))
	}
}

func TestDOMScrollKeepsFrameAndShadowIdentityAndDoesNotTurnReadsIntoInputs(t *testing.T) {
	pageHTML := `<!doctype html><html><body>
<button data-testid="hidden" style="display:none">Hidden</button>
<div aria-hidden="true"><button>Accessibility hidden</button></div>
<div id="shadow" style="margin-top:1800px"></div>
<iframe id="frame" style="margin-top:1800px" srcdoc="<button data-testid='frame-button' onclick='this.textContent=&quot;Frame done&quot;'>Frame action</button>"></iframe>
<script>const root=document.querySelector('#shadow').attachShadow({mode:'open'});root.innerHTML='<button data-testid="shadow-button">Shadow action</button>';root.querySelector('button').onclick=e=>e.target.textContent='Shadow done';</script>
</body></html>`
	// Keep the fixture deliberately outside the viewport. No special product
	// page layout, larger window or test-side scrolling may expose its targets.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(pageHTML))
	}))
	defer server.Close()
	pageURL := server.URL + "/"
	base := chromeFixture(t, pageURL)
	m, db, s, d, obs, _ := managerFixture(t)
	m.adapters[d.Platform] = &liveCDPAdapter{base: base, app: s.App}
	var binding Binding
	var err error
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		binding, err = m.Bind(context.Background(), s, d, obs, BindRequest{URL: pageURL})
		if err == nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer m.CloseOwner(context.Background(), s.WorkspaceID, s.OwnerID)
	roleSelector := Selector{Steps: []SelectorStep{{Kind: "role", Value: "button"}}}
	if got := currentInspection(t, m, s, d, obs, binding, roleSelector); got.Total != 0 {
		t.Fatal("hidden buttons entered the accessible role query", got)
	}
	for _, target := range []struct {
		root Root
		text string
	}{{Root{Kind: "shadow", Selector: "#shadow"}, "Shadow done"}, {Root{Kind: "frame", Selector: "#frame", ExpectedURL: "about:srcdoc"}, "Frame done"}} {
		child, err := m.Bind(context.Background(), s, d, obs, BindRequest{URL: pageURL, ParentContextID: binding.ContextID, RootPath: []Root{target.root}})
		if err != nil {
			t.Fatal(err)
		}
		selector := roleSelector
		for n := 0; n < 2; n++ {
			inspection := currentInspection(t, m, s, d, obs, child, selector)
			if len(inspection.Elements) != 1 || inspection.Elements[0].Visible {
				t.Fatal("offscreen read changed the viewport or lost the target", inspection)
			}
		}
		inspection := currentInspection(t, m, s, d, obs, child, selector)
		if receipt := liveAction(t, m, db, s, &d, &obs, inspection, selector, "web.scroll", nil); receipt.Outcome != "native_settled_ok" {
			t.Fatal("owned scroll failed", receipt)
		}
		inspection = currentInspection(t, m, s, d, obs, child, selector)
		if !inspection.Elements[0].Visible {
			t.Fatal("scroll did not expose the retained target", inspection)
		}
		if receipt := liveAction(t, m, db, s, &d, &obs, inspection, selector, "web.click", nil); receipt.Outcome != "native_settled_ok" {
			t.Fatal(receipt)
		}
		if got := currentInspection(t, m, s, d, obs, child, selector).Elements[0].Text; got != target.text {
			t.Fatal(got)
		}
	}
	hidden := testID("hidden")
	inspection := currentInspection(t, m, s, d, obs, binding, hidden)
	if receipt := liveAction(t, m, db, s, &d, &obs, inspection, hidden, "web.scroll", nil); receipt.Outcome != "rejected_before_effect" {
		t.Fatal("hidden target was scrolled", receipt)
	}
}
