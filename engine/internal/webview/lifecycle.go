package webview

import (
	"context"
	"errors"
	"sort"
)

func sortBrowsers(browsers []*browserOwner) {
	sort.Slice(browsers, func(i, j int) bool {
		return browserKey(browsers[i].scope, browsers[i].device.DeviceID) < browserKey(browsers[j].scope, browsers[j].device.DeviceID)
	})
}

// These lifecycle operations run with the browser owner locked.
func closePage(page *pageOwner) error {
	if page.closed || page.closeErr != nil {
		return page.closeErr
	}
	page.closeErr = page.page.Close()
	page.closed = page.closeErr == nil
	return page.closeErr
}

// A top-level rebind replaces one page's contexts. Closing the browser
// replaces all of them, including when closing the transport later fails.
// The owner lock excludes Inspect while these captures are detached.
func (m *Manager) dropBindings(ctx context.Context, browser *browserOwner, pageKey string) {
	var removed []*boundContext
	m.mu.Lock()
	for id, entry := range m.bindings {
		if entry.owner == browser && (pageKey == "" || entry.pageKey == pageKey) {
			delete(m.bindings, id)
			removed = append(removed, entry)
		}
	}
	m.mu.Unlock()
	for _, entry := range removed {
		for _, capture := range entry.captures {
			m.evidence.Delete(capture.inspection.EvidenceRef)
			if !browser.closed {
				entry.releaseObject(ctx, capture.objectID)
			}
		}
		entry.captures = nil
	}
}

func (entry *boundContext) releaseObject(ctx context.Context, object string) {
	_, _ = entry.page.Call(ctx, "Runtime.releaseObject", map[string]any{"objectId": object}, false)
}

func (m *Manager) forgetClosedBrowser(browser *browserOwner) {
	if !browser.closed || browser.closeErr != nil {
		return
	}
	m.mu.Lock()
	delete(m.allBrowsers, browser)
	for key, current := range m.browsers {
		if current == browser {
			delete(m.browsers, key)
		}
	}
	m.mu.Unlock()
	browser.pages = nil
}

func (m *Manager) closeBrowser(ctx context.Context, browser *browserOwner) error {
	if browser.closed {
		return browser.closeErr
	}
	browser.closed = true
	pages := browser.pages
	browser.pages = nil
	m.dropBindings(ctx, browser, "")
	pageKeys := make([]string, 0, len(pages))
	for key := range pages {
		pageKeys = append(pageKeys, key)
	}
	sort.Strings(pageKeys)
	var failures []error
	for _, key := range pageKeys {
		if err := closePage(pages[key]); err != nil {
			failures = append(failures, err)
		}
	}
	if err := browser.browser.Close(); err != nil {
		failures = append(failures, err)
	}
	browser.closeErr = errors.Join(failures...)
	return browser.closeErr
}

// CloseAttempt retires that attempt's browsers, pages and adapter-owned
// connections/forwards. The caller first revokes/drains its operations and
// commits every returned snapshot and tool receipt. Native Authority and
// manual-session ownership remain independent.
func (m *Manager) CloseAttempt(ctx context.Context, workspace, attempt string) error {
	if workspace == "" || attempt == "" {
		return errors.New("WEBVIEW_ATTEMPT_REQUIRED")
	}
	key := attemptKey(workspace, attempt)
	m.mu.Lock()
	m.closedAttempts[key] = true
	pending := []<-chan struct{}{}
	for opening := range m.openingCalls {
		if opening.scope.WorkspaceID == workspace && opening.scope.AttemptID == attempt {
			pending = append(pending, opening.done)
		}
	}
	m.mu.Unlock()
	if err := waitBrowserOpenings(ctx, pending); err != nil {
		return err
	}
	m.mu.Lock()
	browsers := make([]*browserOwner, 0, len(m.allBrowsers))
	for browser := range m.allBrowsers {
		if browser.scope.WorkspaceID == workspace && browser.scope.AttemptID == attempt {
			browsers = append(browsers, browser)
		}
	}
	m.mu.Unlock()
	sortBrowsers(browsers)
	var failures []error
	for _, browser := range browsers {
		browser.mu.Lock()
		if err := m.closeBrowser(ctx, browser); err != nil {
			failures = append(failures, err)
		} else {
			m.forgetClosedBrowser(browser)
		}
		browser.mu.Unlock()
	}
	m.mu.Lock()
	if len(failures) == 0 {
		delete(m.closedAttempts, key)
	}
	m.mu.Unlock()
	return errors.Join(failures...)
}
