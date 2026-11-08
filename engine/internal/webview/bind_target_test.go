package webview

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// Reproduce the iOS relay's stale listing while retaining a real debugger and
// actual DOM. The binding must validate the document, not trust this metadata.
type staleListingBrowser struct {
	Browser
	url         string
	attachments int
}

func (b staleListingBrowser) Targets(ctx context.Context) (Inventory, error) {
	value, err := b.Browser.Targets(ctx)
	if err != nil {
		return Inventory{}, err
	}
	for index := range value.Targets {
		value.Targets[index].URL = b.url
	}
	return value, nil
}

func (b *staleListingBrowser) Attach(ctx context.Context, inventory Inventory, id string) (Page, error) {
	b.attachments++
	if b.attachments > 1 {
		return nil, errors.New("page already has a debugger connection")
	}
	return b.Browser.Attach(ctx, inventory, id)
}

func TestExplicitPageBindingChecksLiveDocumentDespiteStaleDiscoveryURL(t *testing.T) {
	base, initialURL := chromeDocumentFixture(t, `<p data-testid="result">Preserved document</p>`)
	currentURL := initialURL + "#changed"
	m, _, scope, device, anchor, _ := managerFixture(t)
	adapter := &liveCDPAdapter{base: base, app: scope.App}
	browser, err := adapter.Open(context.Background(), device, scope.App, Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	var targetID string
	inventory, err := browser.Targets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range inventory.Targets {
		if target.URL == initialURL {
			targetID = target.TargetID
		}
	}
	if targetID == "" {
		t.Fatal("loaded fixture document was not advertised")
	}
	listing := &staleListingBrowser{Browser: browser, url: initialURL}
	m.adapters[device.Platform] = browserOpenAdapter(func(context.Context, contracts.Device, string, Options, Resources) (Browser, error) {
		return listing, nil
	})
	first, err := m.Bind(context.Background(), scope, device, anchor, BindRequest{URL: initialURL, TargetID: targetID})
	if err != nil {
		t.Fatal(err)
	}
	firstEntry, err := m.entry(scope, device, first.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := firstEntry.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": "location.hash = 'changed'; undefined", "returnByValue": true}, true); err != nil {
		t.Fatal(err)
	}
	bound, err := m.Bind(context.Background(), scope, device, anchor, BindRequest{URL: currentURL, TargetID: targetID})
	if err != nil || bound.URL != currentURL || bound.TargetID != targetID {
		t.Fatal("current document was rejected because discovery metadata lagged", bound, err)
	}
	inspection := currentInspection(t, m, scope, device, anchor, bound, testID("result"))
	if len(inspection.Elements) != 1 || inspection.Elements[0].Text != "Preserved document" {
		t.Fatal(inspection)
	}
	if listing.attachments != 1 || bound.ContextID == first.ContextID || bound.DocumentID == first.DocumentID {
		t.Fatal("navigation must create a new document binding on the existing page connection", listing.attachments, first, bound)
	}
	if _, err := m.Inspect(context.Background(), scope, device, anchor, InspectRequest{ContextID: first.ContextID, Selector: testID("result")}); err == nil {
		t.Fatal("old document binding survived navigation")
	}
	for _, request := range []BindRequest{
		{URL: initialURL, TargetID: targetID},
		{URL: currentURL, TargetID: "another-page"},
		{URL: currentURL},
	} {
		if binding, err := m.Bind(context.Background(), scope, device, anchor, request); err == nil || binding.ContextID != "" {
			t.Fatal("incorrect document URL or unowned target was bound", request, binding, err)
		}
	}
}

// A page's advertised URL is not proof that its initial Document has committed.
// Hold the response before headers to keep Chrome's old document live, then
// publish the real page and bind it once over the same debugger connection.
func TestBindingRejectsAdvertisedURLBeforeDocumentCommit(t *testing.T) {
	requested, loaded, commit := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var requestOnce, loadedOnce, commitOnce sync.Once
	release := func() { commitOnce.Do(func() { close(commit) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fixture-ready" {
			loadedOnce.Do(func() { close(loaded) })
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		requestOnce.Do(func() { close(requested) })
		select {
		case <-commit:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<p data-testid="result">Committed document</p><script>addEventListener('load',()=>fetch('/fixture-ready'),{once:true});</script>`)
	}))
	t.Cleanup(func() { release(); server.Close() })
	initialURL := server.URL + "/"
	base := chromeFixture(t, initialURL)
	select {
	case <-requested:
	case <-time.After(5 * time.Second):
		t.Fatal("initial navigation did not request the fixture")
	}
	m, _, scope, device, anchor, _ := managerFixture(t)
	adapter := &liveCDPAdapter{base: base, app: scope.App}
	browser, err := adapter.Open(context.Background(), device, scope.App, Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	inventory, err := browser.Targets(context.Background())
	if err != nil || len(inventory.Targets) != 1 {
		t.Fatal("isolated initial target missing", inventory, err)
	}
	targetID := inventory.Targets[0].TargetID
	listing := &staleListingBrowser{Browser: browser, url: initialURL}
	m.adapters[device.Platform] = browserOpenAdapter(func(context.Context, contracts.Device, string, Options, Resources) (Browser, error) {
		return listing, nil
	})
	request := BindRequest{URL: initialURL, TargetID: targetID}
	binding, err := m.Bind(context.Background(), scope, device, anchor, request)
	if err == nil || binding.ContextID != "" || len(m.bindings) != 0 {
		t.Fatal("discovery metadata authorized an uncommitted Document", binding, err)
	}
	if err.Error() != "WEBVIEW_DOCUMENT_UNAVAILABLE" {
		t.Fatal("binding did not reach the live Document check", err)
	}
	owner, err := m.browser(context.Background(), scope, device, false)
	if err != nil || len(owner.pages) != 1 {
		t.Fatal("failed bind lost its owned page connection", err)
	}
	for _, owned := range owner.pages {
		raw, err := owned.page.Call(context.Background(), "Runtime.evaluate", map[string]any{"expression": "document.URL", "returnByValue": true}, false)
		var liveURL string
		if err != nil || remoteValue(raw, &liveURL) != nil || liveURL != "about:blank" {
			t.Fatal("initial navigation did not retain its old Document", string(raw), err)
		}
		t.Logf("before commit: discovered URL=%q; live Document URL=%q", inventory.Targets[0].URL, liveURL)
	}
	release()
	select {
	case <-loaded:
	case <-time.After(5 * time.Second):
		t.Fatal("committed fixture document did not finish loading")
	}
	binding, err = m.Bind(context.Background(), scope, device, anchor, request)
	if err != nil {
		t.Fatal("fresh binding rejected the committed Document", err)
	}
	inspection := currentInspection(t, m, scope, device, anchor, binding, testID("result"))
	if len(inspection.Elements) != 1 || inspection.Elements[0].Text != "Committed document" || listing.attachments != 1 {
		t.Fatal("binding lost the real document or reattached", inspection, listing.attachments)
	}
}
