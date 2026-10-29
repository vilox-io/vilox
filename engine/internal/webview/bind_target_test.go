package webview

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"net/http"
	"net/http/httptest"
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

func (b *staleListingBrowser) Attach(ctx context.Context, id string) (Page, error) {
	b.attachments++
	if b.attachments > 1 {
		return nil, errors.New("page already has a debugger connection")
	}
	return b.Browser.Attach(ctx, id)
}

func TestExplicitPageBindingChecksLiveDocumentDespiteStaleDiscoveryURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<p data-testid="result">Preserved document</p>`))
	}))
	defer server.Close()
	initialURL := server.URL + "/"
	currentURL := initialURL + "#changed"
	m, _, scope, device, anchor, _ := managerFixture(t)
	adapter := &liveCDPAdapter{base: chromeFixture(t, initialURL), app: scope.App}
	browser, err := adapter.Open(context.Background(), device, scope.App, Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	var targetID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		inventory, err := browser.Targets(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, target := range inventory.Targets {
			if target.URL == initialURL {
				targetID = target.TargetID
			}
		}
		if targetID != "" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if targetID == "" {
		t.Fatal("isolated page did not load")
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
