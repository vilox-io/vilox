package authority

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// A reset row keeps its stable identity but loses the live fields every
// preparation reads. One discovery observation must republish them.
func TestDiscoveryRepublishesResetDeviceIdentity(t *testing.T) {
	ctx := context.Background()
	db := testStore(t)
	a := New(db, nil, nil)
	now := store.Now()
	deviceID := "device_reset"
	identityRef := "ios:simulator:AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"
	debugTarget := "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"
	putTestDocument(t, db, "device", deviceID, "", contracts.Device{
		DeviceID: deviceID, PlatformIdentityRef: identityRef, Platform: "ios", Kind: "simulator",
		Alias: "lab simulator", BootIdentity: "boot_old", Epoch: "1",
		DebugTarget: "old-target", ConnectionGeneration: "generation_old", SessionID: "session_old",
		Presence: contracts.DevicePresence{Status: "present", Basis: "old process", Carriers: []contracts.DeviceCarrier{{DebugTarget: "old-target", State: "available"}}},
	})
	putTestDocument(t, db, "device_alias", deviceID, "", map[string]string{"alias": "lab simulator"})
	if err := db.ResetRuntimeState(ctx); err != nil {
		t.Fatal(err)
	}
	var reset contracts.Device
	if _, err := db.Get(ctx, "device", deviceID, &reset); err != nil {
		t.Fatal(err)
	}
	if reset.DebugTarget != "" || reset.ConnectionGeneration != "" || reset.SessionID != "" {
		t.Fatalf("reset kept live fields: %#v", reset)
	}
	reset.Epoch = ""
	if err := db.Put(ctx, "device", deviceID, "", reset); err != nil {
		t.Fatal(err)
	}

	observed := contracts.Device{
		Platform: "ios", Kind: "simulator", PlatformIdentityRef: identityRef, DebugTarget: debugTarget,
		BootIdentity: "boot_live", ConnectionGeneration: "generation_live",
		Presence:  contracts.DevicePresence{Status: "present", CheckedAt: now, Carriers: []contracts.DeviceCarrier{{DebugTarget: debugTarget, Kind: "local", State: "available"}}},
		Readiness: map[string]contracts.Readiness{"debug": {Status: "ready", Basis: "live"}},
	}
	if err := a.updateInventoryDevice(ctx, deviceID, []contracts.Device{observed}, nil); err != nil {
		t.Fatal(err)
	}

	var stored contracts.Device
	if _, err := db.Get(ctx, "device", deviceID, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.DebugTarget != debugTarget || stored.BootIdentity != "boot_live" || stored.ConnectionGeneration != "generation_live" {
		t.Fatalf("discovery did not republish live identity: %#v", stored)
	}
	if stored.DeviceID != deviceID || stored.PlatformIdentityRef != identityRef || stored.Alias != "lab simulator" {
		t.Fatalf("discovery changed stable identity: %#v", stored)
	}
	if stored.Epoch != "1" {
		t.Fatalf("discovery did not repair missing epoch: %#v", stored)
	}
	if stored.Presence.Status != "present" || len(stored.Presence.Carriers) != 1 || stored.Presence.Carriers[0].DebugTarget != debugTarget {
		t.Fatalf("presence not republished: %#v", stored.Presence)
	}
}
