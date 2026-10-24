package webview

import (
	"context"
	"sync/atomic"
	"testing"
)

func TestWebKitInventoryUsesTwoNativeReadsForTheSameRelayGeneration(t *testing.T) {
	ctx := context.Background()
	var nativeReads, protocolCalls atomic.Int64
	verify := func(context.Context) (WebKitOwner, error) {
		nativeReads.Add(1)
		return WebKitOwner{Native: inventoryOwner("dev.vilox.demo", "10", 1), ApplicationIdentifier: "dev.vilox.demo"}, nil
	}
	browser, err := NewWebKitBrowser(ctx, "dev.vilox.demo", inspectorDouble("dev.vilox.demo", false, &protocolCalls), verify, &resourcesDouble{closed: map[string]bool{}})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	expected, err := browser.Verify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		nativeReads.Store(0)
		inventory, err := browser.Targets(ctx)
		if err != nil || inventory.Owner != expected || len(inventory.Targets) != 1 || inventory.Targets[0].TargetID != "PID:10/7" || nativeReads.Load() != 2 {
			t.Fatal("WebKit inventory repeated or separated native/relay verification", inventory, nativeReads.Load(), err)
		}
	}
}

func TestWebKitInventoryRejectsChangesInsideItsNativeAndRelayBoundary(t *testing.T) {
	for _, changed := range []string{"native-process", "relay-generation", "relay-disconnected", "relay-bundle"} {
		t.Run(changed, func(t *testing.T) {
			ctx := context.Background()
			var browser *WebKitBrowser
			var nativeReads, protocolCalls atomic.Int64
			var changeEnabled atomic.Bool
			verify := func(context.Context) (WebKitOwner, error) {
				call := nativeReads.Add(1)
				owner := WebKitOwner{Native: inventoryOwner("dev.vilox.demo", "10", 1), ApplicationIdentifier: "dev.vilox.demo"}
				if changeEnabled.Load() && call == 2 {
					if changed == "native-process" {
						owner.Native.ProcessStart = "new-birth"
					} else {
						browser.wire.mu.Lock()
						app := browser.wire.apps["PID:10"]
						app.Generation++
						if changed == "relay-bundle" {
							app.Bundle = "another.app"
						}
						browser.wire.apps["PID:10"] = app
						if changed == "relay-disconnected" {
							delete(browser.wire.apps, "PID:10")
						}
						browser.wire.mu.Unlock()
					}
				}
				return owner, nil
			}
			var err error
			browser, err = NewWebKitBrowser(ctx, "dev.vilox.demo", inspectorDouble("dev.vilox.demo", false, &protocolCalls), verify, &resourcesDouble{closed: map[string]bool{}})
			if err != nil {
				t.Fatal(err)
			}
			defer browser.Close()
			nativeReads.Store(0)
			changeEnabled.Store(true)
			inventory, err := browser.Targets(ctx)
			if err == nil || len(inventory.Targets) != 0 || inventory.Owner != (Owner{}) || nativeReads.Load() != 2 {
				t.Fatal("inventory crossed native/relay generation or published partial targets", inventory, nativeReads.Load(), err)
			}
		})
	}
}

func TestParentBindRetainsItsWholeDocumentOwnerBoundary(t *testing.T) {
	m, _, scope, device, observation, browser := managerFixture(t)
	parent, err := m.Bind(context.Background(), scope, device, observation, BindRequest{URL: "https://fixture.invalid/"})
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	browser.verifyHook = func() error {
		reads++
		if reads == 2 {
			browser.owner.ProcessStart = "restarted-during-root-resolution"
		}
		return nil
	}
	child, err := m.Bind(context.Background(), scope, device, observation, BindRequest{URL: parent.URL, ParentContextID: parent.ContextID, RootPath: []Root{{Kind: "shadow", Selector: "#host"}}})
	if err == nil || child.ContextID != "" || reads != 2 || len(m.bindings) != 1 {
		t.Fatal("parent binding bypassed final document owner verification", child, reads, len(m.bindings), err)
	}
}
