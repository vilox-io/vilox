package webview

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"github.com/gorilla/websocket"
)

func inventoryHTTP(t *testing.T, listing func(), attached func()) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/list" {
			if listing != nil {
				listing()
			}
			_ = json.NewEncoder(w).Encode([]map[string]string{{"id": "page", "type": "page", "title": "fixture", "url": "https://fixture.invalid/", "webSocketDebuggerUrl": "ws://127.0.0.1:9/devtools/page/page"}})
			return
		}
		if r.URL.Path != "/devtools/page/page" {
			http.NotFound(w, r)
			return
		}
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if attached != nil {
			attached()
		}
		for {
			var request struct{ ID int }
			if err := conn.ReadJSON(&request); err != nil {
				return
			}
			if err := conn.WriteJSON(map[string]any{"id": request.ID, "result": map[string]any{"result": map[string]any{"objectId": "fixture-document"}}}); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func inventoryOwner(app, pid string, generation int64) Owner {
	return Owner{App: app, ProcessID: pid, ProcessStart: fmt.Sprint(generation), Proof: "process-proof-" + fmt.Sprint(generation)}
}

func TestManagerCDPInventoryUsesTwoFreshOwnerReads(t *testing.T) {
	m, _, scope, device, observation, _ := managerFixture(t)
	var reads, lists atomic.Int64
	server := inventoryHTTP(t, func() { lists.Add(1) }, nil)
	member, err := NewCDPBrowser(server.URL, scope.App, func(context.Context) (Owner, error) {
		reads.Add(1)
		return inventoryOwner(scope.App, "10", 1), nil
	}, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	browser, err := NewBrowserSet([]BrowserMember{{Key: "socket", Browser: member}})
	if err != nil {
		t.Fatal(err)
	}
	m.adapters[device.Platform] = browserOpenAdapter(func(context.Context, contracts.Device, string, Options, Resources) (Browser, error) {
		return browser, nil
	})
	// Initial setup establishes its pinned owner separately from target reads.
	if _, err := m.browser(context.Background(), scope, device, false); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		reads.Store(0)
		lists.Store(0)
		targets, err := m.Targets(context.Background(), scope, device, observation)
		if err != nil || len(targets) != 1 || reads.Load() != 2 || lists.Load() != 1 {
			t.Fatal("Manager repeated platform verification or reused a stale inventory", targets, reads.Load(), lists.Load(), err)
		}
	}
	reads.Store(0)
	lists.Store(0)
	parent, err := m.Bind(context.Background(), scope, device, observation, BindRequest{URL: "https://fixture.invalid/"})
	// One rebind check, two inventory checks, then the final document check
	// enclose attachment from that inventory without a second target listing.
	if err != nil || reads.Load() != 4 || lists.Load() != 1 {
		t.Fatal("bind lost its rebind, inventory attachment, or final document boundary", parent, reads.Load(), lists.Load(), err)
	}
	reads.Store(0)
	lists.Store(0)
	_, err = m.Bind(context.Background(), scope, device, observation, BindRequest{URL: parent.URL, ParentContextID: parent.ContextID, RootPath: []Root{{Kind: "shadow", Selector: "#host"}}})
	if err != nil || reads.Load() != 2 || lists.Load() != 0 {
		t.Fatal("parent bind lost its before/after boundary or reopened inventory", reads.Load(), lists.Load(), err)
	}
}

func TestSingleBrowserInventoryRejectsOwnerChangeDuringRead(t *testing.T) {
	const app = "example.app"
	var generation, reads atomic.Int64
	generation.Store(1)
	server := inventoryHTTP(t, func() { generation.Store(2) }, nil)
	member, err := NewCDPBrowser(server.URL, app, func(context.Context) (Owner, error) {
		reads.Add(1)
		return inventoryOwner(app, "10", generation.Load()), nil
	}, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	browser, err := NewBrowserSet([]BrowserMember{{Key: "socket", Browser: member}})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	inventory, err := browser.Targets(context.Background())
	if err == nil || inventory.Owner != (Owner{}) || len(inventory.Targets) != 0 || reads.Load() != 2 {
		t.Fatal("single-member inventory published across a process change", inventory, reads.Load(), err)
	}
}

func TestManagerCDPInventoryRejectsChangedPinnedOwner(t *testing.T) {
	for _, moment := range []string{"before-read", "during-http", "during-attach"} {
		t.Run(moment, func(t *testing.T) {
			m, _, scope, device, observation, _ := managerFixture(t)
			var generation atomic.Int64
			generation.Store(1)
			server := inventoryHTTP(t, func() {
				if moment == "during-http" {
					generation.Store(2)
				}
			}, func() {
				if moment == "during-attach" {
					generation.Store(2)
				}
			})
			browser, err := NewCDPBrowser(server.URL, scope.App, func(context.Context) (Owner, error) {
				return inventoryOwner(scope.App, "10", generation.Load()), nil
			}, func(context.Context) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			m.adapters[device.Platform] = browserOpenAdapter(func(context.Context, contracts.Device, string, Options, Resources) (Browser, error) {
				return browser, nil
			})
			if _, err := m.browser(context.Background(), scope, device, false); err != nil {
				t.Fatal(err)
			}
			if moment == "before-read" {
				generation.Store(2)
			}
			if moment == "during-attach" {
				binding, err := m.Bind(context.Background(), scope, device, observation, BindRequest{URL: "https://fixture.invalid/"})
				if err == nil || binding.ContextID != "" || len(m.bindings) != 0 {
					t.Fatal("attachment crossed the pinned process generation", binding, err)
				}
			} else if targets, err := m.Targets(context.Background(), scope, device, observation); err == nil || len(targets) != 0 {
				t.Fatal("inventory published a changed process", targets, err)
			}
		})
	}
}

func TestBrowserSetInventoryChecksEarlierMembersAfterLaterReads(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			const app = "dev.vilox.demo"
			var generation atomic.Int64
			generation.Store(1)
			var firstReads, secondReads atomic.Int64
			firstServer := inventoryHTTP(t, nil, nil)
			secondServer := inventoryHTTP(t, func() {
				if changed {
					generation.Store(2)
				}
			}, nil)
			first, err := NewCDPBrowser(firstServer.URL, app, func(context.Context) (Owner, error) {
				firstReads.Add(1)
				return inventoryOwner(app, "10", generation.Load()), nil
			}, func(context.Context) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			second, err := NewCDPBrowser(secondServer.URL, app, func(context.Context) (Owner, error) {
				secondReads.Add(1)
				return inventoryOwner(app, "20", 1), nil
			}, func(context.Context) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			set, err := NewBrowserSet([]BrowserMember{{Key: "a", Browser: first}, {Key: "b", Browser: second}})
			if err != nil {
				t.Fatal(err)
			}
			defer set.Close()
			inventory, err := set.Targets(context.Background())
			if changed {
				if err == nil || inventory.Owner != (Owner{}) || len(inventory.Targets) != 0 {
					t.Fatal("later member hid an earlier process generation change", inventory, err)
				}
			} else if err != nil || len(inventory.Targets) != 2 || firstReads.Load() != 3 || secondReads.Load() != 3 {
				t.Fatal("aggregate did not use member bookends plus one final pass", inventory, firstReads.Load(), secondReads.Load(), err)
			}
		})
	}
}

func TestManagerInventoryCannotPublishDuringOwnerClosure(t *testing.T) {
	m, _, scope, device, observation, _ := managerFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	server := inventoryHTTP(t, func() { close(entered); <-release }, nil)
	browser, err := NewCDPBrowser(server.URL, scope.App, func(context.Context) (Owner, error) {
		return inventoryOwner(scope.App, "10", 1), nil
	}, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	m.adapters[device.Platform] = browserOpenAdapter(func(context.Context, contracts.Device, string, Options, Resources) (Browser, error) {
		return browser, nil
	})
	readDone := make(chan error, 1)
	go func() { _, err := m.Targets(context.Background(), scope, device, observation); readDone <- err }()
	<-entered
	closeDone := make(chan error, 1)
	go func() {
		_, err := m.CloseDeviceOwner(context.Background(), scope.WorkspaceID, scope.OwnerID, device.DeviceID)
		closeDone <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		closed := m.scopeClosed(scope, device.DeviceID)
		m.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("close did not fence inventory publication")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	if err := <-readDone; err == nil {
		t.Fatal("in-flight inventory published after its owner closed")
	}
	if err := <-closeDone; err != nil {
		t.Fatal("completed read prevented exact owner retirement", err)
	}
}
