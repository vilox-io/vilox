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

// These lifecycle operations run with exclusive access to the browser.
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
// Browser admission excludes Inspect while these captures are detached.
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
	key := browserKey(browser.scope, browser.device.DeviceID)
	if m.browsers[key] == browser {
		delete(m.browsers, key)
	}
	m.mu.Unlock()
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
	return m.closeMatching(ctx, m.closedAttempts, attemptKey(workspace, attempt), func(scope Scope, _ string) bool {
		return scope.WorkspaceID == workspace && scope.AttemptID == attempt
	})
}

// Seal admission before waiting. An opening can still publish a browser, so
// collect the actual owners only after all registered calls have retired.
func (m *Manager) closeMatching(ctx context.Context, closed map[string]bool, key string, matches func(Scope, string) bool) error {
	m.mu.Lock()
	closed[key] = true
	var pending []<-chan struct{}
	for _, calls := range m.calls {
		if matches(calls.scope, calls.device) {
			pending = append(pending, calls.done)
		}
	}
	m.mu.Unlock()
	if err := waitBrowserCalls(ctx, pending); err != nil {
		return err
	}
	m.mu.Lock()
	var browsers []*browserOwner
	for _, browser := range m.browsers {
		if matches(browser.scope, browser.device.DeviceID) {
			browsers = append(browsers, browser)
		}
	}
	m.mu.Unlock()
	sortBrowsers(browsers)
	var failures []error
	for _, browser := range browsers {
		browser.closeMu.Lock()
		if err := m.closeBrowser(ctx, browser); err != nil {
			failures = append(failures, err)
		} else {
			m.forgetClosedBrowser(browser)
		}
		browser.closeMu.Unlock()
	}
	m.mu.Lock()
	if len(failures) == 0 {
		delete(closed, key)
	}
	m.mu.Unlock()
	return errors.Join(failures...)
}
