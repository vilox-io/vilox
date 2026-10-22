package webview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"howett.net/plist"
)

// This is the identity-stripped shape observed from the iOS 27 relay. Activity
// was <integer>2</integer>; Ready/Proxy were separate plist booleans. Decode the
// actual plist representation, rather than passing an invented Go bool peer.
func activityMessage(t *testing.T, selector, activity string) map[string]any {
	t.Helper()
	field := ""
	if activity != "" {
		field = "<key>WIRIsApplicationActiveKey</key>" + activity
	}
	entry := `<key>WIRApplicationIdentifierKey</key><string>PID:10</string>
<key>WIRApplicationBundleIdentifierKey</key><string>dev.vilox.demo</string>
<key>WIRApplicationNameKey</key><string>Demo</string>
<key>WIRIsApplicationReadyKey</key><true/>
<key>WIRIsApplicationProxyKey</key><false/>` + field
	argument := entry
	if selector == "_rpc_reportConnectedApplicationList:" {
		argument = "<key>WIRApplicationDictionaryKey</key><dict><key>PID:10</key><dict>" + entry + "</dict></dict>"
	}
	raw := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>__selector</key><string>%s</string>
<key>__argument</key><dict>%s</dict></dict></plist>`, selector, argument)
	var message map[string]any
	if _, err := plist.Unmarshal([]byte(raw), &message); err != nil {
		t.Fatal(err)
	}
	return message
}

func activityWire() *inspectorWire {
	return &inspectorWire{apps: map[string]inspectorApp{}, pages: map[string]map[string]inspectorPage{}, listing: map[string]uint64{}, changed: make(chan struct{}), messages: make(chan json.RawMessage, 1), identifier: "activity-fixture"}
}

func TestWebKitApplicationActivitySupportedPlistProfile(t *testing.T) {
	for _, test := range []struct {
		name, field string
		valid       bool
		active      bool
	}{
		{"boolean-active", "<true/>", true, true},
		{"boolean-inactive", "<false/>", true, false},
		{"integer-inactive", "<integer>0</integer>", true, false},
		{"integer-active", "<integer>1</integer>", true, true},
		{"ios27-active", "<integer>2</integer>", true, true},
		{"unknown-integer", "<integer>3</integer>", false, false},
		{"negative", "<integer>-1</integer>", false, false},
		{"integral-float", "<real>1.0</real>", false, false},
		{"fractional", "<real>0.5</real>", false, false},
		{"string-true", "<string>true</string>", false, false},
		{"string-integer", "<string>2</string>", false, false},
		{"array", "<array><true/></array>", false, false},
		{"dictionary", "<dict/>", false, false},
		{"missing", "", false, false},
	} {
		for _, selector := range []string{"_rpc_reportConnectedApplicationList:", "_rpc_applicationConnected:", "_rpc_applicationUpdated:"} {
			t.Run(test.name+"/"+selector, func(t *testing.T) {
				wire := activityWire()
				err := wire.receive(activityMessage(t, selector, test.field))
				if !test.valid {
					if err == nil || err.Error() != "WEBKIT_APP_ACTIVE_STATE_REQUIRED" || len(wire.apps) != 0 {
						t.Fatal("invalid activity granted an App", err, wire.apps)
					}
					return
				}
				app, found := wire.apps["PID:10"]
				if err != nil || !found || app.Active != test.active || app.PID != "10" || app.Bundle != "dev.vilox.demo" {
					t.Fatal("supported activity lost state or identity", app, err)
				}
			})
		}
	}
}

func TestWebKitIntegerActivityDoesNotReplaceNativeOwnerOrBundleProof(t *testing.T) {
	for _, test := range []struct {
		name, app, pid, bundle, code string
		err                          error
	}{
		{"owner-error", "dev.vilox.demo", "10", "dev.vilox.demo", "WEBKIT_NATIVE_APP_OWNER_UNCONFIRMED", errors.New("foreground unavailable")},
		{"owner-app", "other.app", "10", "dev.vilox.demo", "WEBKIT_NATIVE_APP_OWNER_UNCONFIRMED", nil},
		{"owner-pid", "dev.vilox.demo", "", "dev.vilox.demo", "WEBKIT_NATIVE_APP_OWNER_UNCONFIRMED", nil},
		{"wire-bundle", "dev.vilox.demo", "10", "other.app", "WEBKIT_NATIVE_APP_PROCESS_NOT_ACTIVE", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := activityWire()
			if err := wire.receive(activityMessage(t, "_rpc_reportConnectedApplicationList:", "<integer>2</integer>")); err != nil {
				t.Fatal(err)
			}
			app := wire.apps["PID:10"]
			app.Bundle = test.bundle
			wire.apps["PID:10"] = app
			browser := &WebKitBrowser{app: "dev.vilox.demo", wire: wire, verify: func(context.Context) (WebKitOwner, error) {
				return WebKitOwner{Native: Owner{App: test.app, ProcessID: test.pid, Proof: "native-fixture"}, ApplicationIdentifier: "dev.vilox.demo"}, test.err
			}}
			if _, _, err := browser.application(context.Background(), wire); err == nil || err.Error() != test.code {
				t.Fatal("integer activity replaced native ownership", err)
			}
		})
	}
}

func TestWebKitIntegerInactiveTransitionInvalidatesOwnerGeneration(t *testing.T) {
	wire := activityWire()
	if err := wire.receive(activityMessage(t, "_rpc_reportConnectedApplicationList:", "<integer>2</integer>")); err != nil {
		t.Fatal(err)
	}
	browser := &WebKitBrowser{app: "dev.vilox.demo", wire: wire, verify: func(context.Context) (WebKitOwner, error) {
		return WebKitOwner{Native: Owner{App: "dev.vilox.demo", ProcessID: "10", Proof: "native-fixture"}, ApplicationIdentifier: "dev.vilox.demo"}, nil
	}}
	before, err := browser.Verify(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := wire.receive(activityMessage(t, "_rpc_applicationUpdated:", "<integer>0</integer>")); err != nil {
		t.Fatal(err)
	}
	if _, err := browser.Verify(context.Background()); err == nil || err.Error() != "WEBKIT_NATIVE_APP_PROCESS_NOT_ACTIVE" {
		t.Fatal("inactive integer still granted an active owner", err)
	}
	if err := wire.receive(activityMessage(t, "_rpc_applicationUpdated:", "<integer>2</integer>")); err != nil {
		t.Fatal(err)
	}
	after, err := browser.Verify(context.Background())
	if err != nil || before == after || before.Proof == after.Proof || before.ProcessStart == after.ProcessStart || wire.apps["PID:10"].Generation != 2 {
		t.Fatal("reactivated App reused its prior owner generation", before, after, err)
	}
}

func TestWebKitIntegerActivityRejectsChangedOrConflictingPID(t *testing.T) {
	t.Run("conflicting-inventory-id", func(t *testing.T) {
		wire := activityWire()
		message := activityMessage(t, "_rpc_reportConnectedApplicationList:", "<integer>2</integer>")
		argument := message["__argument"].(map[string]any)
		apps := argument["WIRApplicationDictionaryKey"].(map[string]any)
		apps["PID:10"].(map[string]any)["WIRApplicationIdentifierKey"] = "PID:11"
		if err := wire.receive(message); err == nil || err.Error() != "WEBKIT_APP_ID_DIFFERS" || len(wire.apps) != 0 {
			t.Fatal("active integer bypassed the advertised PID", err, wire.apps)
		}
	})
	t.Run("native-pid-changed", func(t *testing.T) {
		wire := activityWire()
		if err := wire.receive(activityMessage(t, "_rpc_reportConnectedApplicationList:", "<integer>2</integer>")); err != nil {
			t.Fatal(err)
		}
		calls := 0
		browser := &WebKitBrowser{app: "dev.vilox.demo", wire: wire, verify: func(context.Context) (WebKitOwner, error) {
			calls++
			pid := "10"
			if calls > 1 {
				pid = "11"
			}
			return WebKitOwner{Native: Owner{App: "dev.vilox.demo", ProcessID: pid, Proof: "native-fixture"}, ApplicationIdentifier: "dev.vilox.demo"}, nil
		}}
		if _, err := browser.Verify(context.Background()); err == nil || err.Error() != "WEBKIT_NATIVE_APP_PROCESS_CHANGED" || calls != 2 {
			t.Fatal("active integer followed a different native PID", err, calls)
		}
	})
}
