package appsdk_test

import (
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestSDKClosureRetainsExactPackageVersionUntilFormalClose(t *testing.T) {
	f := sdkSetup(t, "socket")
	session, err := f.m.Connect(t.Context(), "w", f.h.HoldID, "", sdkConnect(""))
	if err != nil {
		t.Fatal(err)
	}
	var closure contracts.ResourceClosure
	if _, err := f.db.Get(t.Context(), "closure", session.SessionID+":app_sdk_session", &closure); err != nil || closure.Metadata["pluginId"] != f.plugin.ID || closure.Metadata["pluginVersion"] != f.plugin.Version {
		t.Fatal("SDK closure lost its installed version", closure, err)
	}
	uses, err := store.ExtensionPackageUses(t.Context(), f.db.Root, f.plugin.ID, f.plugin.Version)
	if err != nil || len(uses) != 1 || uses[0].ResourceID != closure.ResourceID {
		t.Fatal("live SDK package was not durably protected", uses, err)
	}
	if err := f.m.CloseHold(t.Context(), "w", f.h.HoldID); err != nil {
		t.Fatal(err)
	}
	uses, err = store.ExtensionPackageUses(t.Context(), f.db.Root, f.plugin.ID, f.plugin.Version)
	if err != nil || len(uses) != 0 {
		t.Fatal("formally closed SDK session retained its package", uses, err)
	}
}
