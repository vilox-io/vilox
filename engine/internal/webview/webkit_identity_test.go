package webview

import (
	"context"
	"testing"
)

func TestWebKitRelayIdentityUsesProviderProofWithoutPrefixRules(t *testing.T) {
	for _, test := range []struct {
		name, declared, advertised string
		valid                      bool
	}{
		{"simulator-entitlement", "IT.dev.vilox.demo", "IT.dev.vilox.demo", true},
		{"physical-bundle", "dev.vilox.demo", "dev.vilox.demo", true},
		{"arbitrary-prefix", "IT.dev.vilox.demo", "OTHER.dev.vilox.demo", false},
		{"bare-bundle-not-proved", "IT.dev.vilox.demo", "dev.vilox.demo", false},
		{"other-app", "IT.dev.vilox.demo", "IT.other.app", false},
		{"missing-native-proof", "", "IT.dev.vilox.demo", false},
		{"missing-wire-identity", "IT.dev.vilox.demo", "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := activityWire()
			if err := wire.receive(activityMessage(t, "_rpc_reportConnectedApplicationList:", "<integer>2</integer>")); err != nil {
				t.Fatal(err)
			}
			app := wire.apps["PID:10"]
			app.Bundle = test.advertised
			wire.apps["PID:10"] = app
			browser := &WebKitBrowser{app: "dev.vilox.demo", wire: wire, verify: func(context.Context) (WebKitOwner, error) {
				return WebKitOwner{Native: Owner{App: "dev.vilox.demo", ProcessID: "10", ProcessStart: "native-birth", Proof: "installed-executable-digest"}, ApplicationIdentifier: test.declared}, nil
			}}
			owner, err := browser.Verify(context.Background())
			if (err == nil) != test.valid || err == nil && owner.App != "dev.vilox.demo" {
				t.Fatal("relay naming replaced or bypassed native App proof", owner, err)
			}
		})
	}
}

func TestWebKitRelayAndExecutableIdentityArePartOfStableOwner(t *testing.T) {
	wire := activityWire()
	if err := wire.receive(activityMessage(t, "_rpc_reportConnectedApplicationList:", "<integer>2</integer>")); err != nil {
		t.Fatal(err)
	}
	current := WebKitOwner{Native: Owner{App: "dev.vilox.demo", ProcessID: "10", ProcessStart: "native-birth", Proof: "executable-one"}, ApplicationIdentifier: "dev.vilox.demo"}
	browser := &WebKitBrowser{app: "dev.vilox.demo", wire: wire, verify: func(context.Context) (WebKitOwner, error) { return current, nil }}
	first, err := browser.Verify(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	current.ApplicationIdentifier = "IT.dev.vilox.demo"
	app := wire.apps["PID:10"]
	app.Bundle = current.ApplicationIdentifier
	wire.apps["PID:10"] = app
	second, err := browser.Verify(context.Background())
	if err != nil || first == second || first.Proof == second.Proof {
		t.Fatal("relay identity change retained an existing binding owner", first, second, err)
	}
	current.Native.Proof = "executable-two"
	third, err := browser.Verify(context.Background())
	if err != nil || second == third || second.Proof == third.Proof {
		t.Fatal("changed executable retained an existing binding owner", second, third, err)
	}
}

func TestWebKitVerifyRejectsIdentityChangesInsideBookend(t *testing.T) {
	for _, field := range []string{"relay", "birth", "executable"} {
		t.Run(field, func(t *testing.T) {
			wire := activityWire()
			if err := wire.receive(activityMessage(t, "_rpc_reportConnectedApplicationList:", "<integer>2</integer>")); err != nil {
				t.Fatal(err)
			}
			calls := 0
			browser := &WebKitBrowser{app: "dev.vilox.demo", wire: wire, verify: func(context.Context) (WebKitOwner, error) {
				calls++
				owner := WebKitOwner{Native: Owner{App: "dev.vilox.demo", ProcessID: "10", ProcessStart: "first-birth", Proof: "first-executable"}, ApplicationIdentifier: "dev.vilox.demo"}
				if calls == 2 {
					switch field {
					case "relay":
						owner.ApplicationIdentifier = "IT.dev.vilox.demo"
					case "birth":
						owner.Native.ProcessStart = "second-birth"
					case "executable":
						owner.Native.Proof = "second-executable"
					}
				}
				return owner, nil
			}}
			if _, err := browser.Verify(context.Background()); err == nil || err.Error() != "WEBKIT_NATIVE_APP_PROCESS_CHANGED" || calls != 2 {
				t.Fatal("changed native/relay identity admitted a stable read", err, calls)
			}
		})
	}
}

func TestWebKitVerifyRejectsRelayChangesDuringNativeBookend(t *testing.T) {
	for _, field := range []string{"bundle", "activity", "generation", "disconnected"} {
		t.Run(field, func(t *testing.T) {
			wire := activityWire()
			if err := wire.receive(activityMessage(t, "_rpc_reportConnectedApplicationList:", "<integer>2</integer>")); err != nil {
				t.Fatal(err)
			}
			calls := 0
			browser := &WebKitBrowser{app: "dev.vilox.demo", wire: wire, verify: func(context.Context) (WebKitOwner, error) {
				calls++
				if calls == 2 {
					wire.mu.Lock()
					app := wire.apps["PID:10"]
					switch field {
					case "bundle":
						app.Bundle = "other.app"
					case "activity":
						app.Active = false
					case "generation":
						app.Generation++
					}
					wire.apps["PID:10"] = app
					if field == "disconnected" {
						delete(wire.apps, "PID:10")
					}
					wire.mu.Unlock()
				}
				return WebKitOwner{Native: Owner{App: "dev.vilox.demo", ProcessID: "10", ProcessStart: "birth", Proof: "executable"}, ApplicationIdentifier: "dev.vilox.demo"}, nil
			}}
			if _, err := browser.Verify(context.Background()); err == nil || err.Error() != "WEBKIT_NATIVE_APP_PROCESS_CHANGED" || calls != 2 {
				t.Fatal("relay transition retained a stable owner", err, calls)
			}
		})
	}
}
