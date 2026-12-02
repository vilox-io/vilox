package authority

import (
	"context"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// Devices are live-only. After a restart the row is gone; the next discovery
// recreates it under the same stable ID and restores the saved alias.
func TestDiscoveryRecreatesDeviceAfterRestart(t *testing.T) {
	ctx := context.Background()
	db := testStore(t)
	a := New(db, nil, nil)
	identityRef := "ios:simulator:AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"
	debugTarget := "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"
	deviceID := stableDeviceID("ios", identityRef)
	putTestDocument(t, db, "device", deviceID, "", contracts.Device{
		DeviceID: deviceID, PlatformIdentityRef: identityRef, Platform: "ios", Kind: "simulator",
		Alias: "lab simulator", Epoch: "1", DebugTarget: "old-target", SessionID: "session_old",
	})
	putTestDocument(t, db, "device_alias", deviceID, "", map[string]string{"alias": "lab simulator"})
	if err := db.ResetRuntimeState(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Get(ctx, "device", deviceID, &contracts.Device{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("device after restart = %v, want ErrNotFound", err)
	}

	observed := contracts.Device{
		Platform: "ios", Kind: "simulator", PlatformIdentityRef: identityRef, DebugTarget: debugTarget,
		BootIdentity: "boot_live",
		Presence:     contracts.DevicePresence{Status: "present", CheckedAt: store.Now(), Carriers: []contracts.DeviceCarrier{{DebugTarget: debugTarget, Kind: "local", State: "available"}}},
	}
	if err := a.publishInventory(ctx, discoveryResult{platform: "ios", report: providers.Discovery{Devices: []contracts.Device{observed}}}, nil); err != nil {
		t.Fatal(err)
	}
	var stored contracts.Device
	if _, err := db.Get(ctx, "device", deviceID, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Alias != "lab simulator" || stored.Epoch != "1" || stored.SessionID != "" || stored.Presence.Status != "present" {
		t.Fatalf("recreated device = %#v", stored)
	}
}
