package android

import (
	"strings"
	"testing"
)

func TestCurrentTransportID(t *testing.T) {
	inventory := "List of devices attached\n" +
		"10AC5710QH0014Q        device usb:51380224X product:PD2183 model:V2183A device:PD2183 transport_id:37605\n" +
		"emulator-5554          device product:sdk_phone64_arm64 model:Android_SDK_built_for_arm64 device:emu64a transport_id:1\n" +
		"192.168.1.8:37099      offline transport_id:9\n" +
		"0a1b2c3d               unauthorized usb:51380224X transport_id:12\n"

	cases := []struct {
		name      string
		inventory string
		target    string
		id        string
		code      string
	}{
		{name: "usb device resolves its current id", inventory: inventory, target: "10AC5710QH0014Q", id: "37605"},
		{name: "emulator resolves its current id", inventory: inventory, target: "emulator-5554", id: "1"},
		{name: "network target resolves while usable", inventory: strings.Replace(inventory, "offline", "device", 1), target: "192.168.1.8:37099", id: "9"},
		{name: "id drift presents the replacement id, never the stale one", inventory: strings.Replace(inventory, "transport_id:37605", "transport_id:40001", 1), target: "10AC5710QH0014Q", id: "40001"},
		{name: "offline target reports its state", inventory: inventory, target: "192.168.1.8:37099", code: "ANDROID_ADB_TRANSPORT_TARGET_UNAVAILABLE"},
		{name: "unauthorized target reports its state", inventory: inventory, target: "0a1b2c3d", code: "ANDROID_ADB_TRANSPORT_TARGET_UNAVAILABLE"},
		{name: "absent target is lost", inventory: inventory, target: "GONE123", code: "ANDROID_ADB_TRANSPORT_TARGET_LOST"},
		{name: "trailing whitespace in target never matches", inventory: inventory, target: "10AC5710QH0014Q ", code: "ANDROID_ADB_TRANSPORT_TARGET_LOST"},
		{name: "malformed inventory is rejected", inventory: "garbage\n", target: "10AC5710QH0014Q", code: "ANDROID_ADB_INVENTORY_INVALID"},
		{name: "empty inventory is rejected", inventory: "", target: "10AC5710QH0014Q", code: "ANDROID_ADB_INVENTORY_INVALID"},
		{name: "inventory without trailing newline is rejected", inventory: strings.TrimSuffix(inventory, "\n"), target: "10AC5710QH0014Q", code: "ANDROID_ADB_INVENTORY_INVALID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, err := currentTransportID(tc.inventory, tc.target)
			if tc.code == "" {
				if err != nil {
					t.Fatalf("expected id %q, got error %v", tc.id, err)
				}
				if id != tc.id {
					t.Fatalf("expected id %q, got %q", tc.id, id)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected %s, got id %q", tc.code, id)
			}
			if !strings.HasPrefix(err.Error(), tc.code) {
				t.Fatalf("expected %s, got %v", tc.code, err)
			}
		})
	}
}

func TestCurrentTransportIDStateDetail(t *testing.T) {
	inventory := "List of devices attached\n192.168.1.8:37099 offline transport_id:9\n"
	_, err := currentTransportID(inventory, "192.168.1.8:37099")
	if err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("unavailable error must carry the reported state, got %v", err)
	}
}
