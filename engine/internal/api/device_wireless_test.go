package api

import "testing"

func TestWirelessConnectSelection(t *testing.T) {
	tests := []struct {
		name   string
		params map[string]any
		target string
		device string
		err    string
	}{
		{name: "explicit target", params: map[string]any{"platform": "ios", "target": "22222222-2222-2222-2222-222222222222"}, target: "22222222-2222-2222-2222-222222222222"},
		{name: "explicit target wins over device", params: map[string]any{"target": "192.0.2.10:5555", "deviceId": "device_test"}, target: "192.0.2.10:5555"},
		{name: "device auto selection", params: map[string]any{"platform": "ios", "deviceId": "device_test"}, device: "device_test"},
		{name: "neither target nor device", params: map[string]any{"platform": "ios"}, err: "WIRELESS_DEVICE_REQUIRED"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			target, device, err := wirelessConnectSelection(test.params)
			if test.err != "" {
				if err == nil || err.Error() != test.err {
					t.Fatalf("error = %v, want %s", err, test.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if target != test.target || device != test.device {
				t.Fatalf("selection = (%q, %q), want (%q, %q)", target, device, test.target, test.device)
			}
		})
	}
}

func TestWirelessDeviceNotFoundMessage(t *testing.T) {
	const want = "请确认 iPhone 与 Mac 在同一 Wi-Fi，且已在 Xcode 或本机配对过一次。"
	if message := publicMessage("WIRELESS_DEVICE_NOT_FOUND"); message != want {
		t.Fatalf("message = %q", message)
	}
}
