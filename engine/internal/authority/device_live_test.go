package authority

import (
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
)

func preparedDevice() contracts.Device {
	return contracts.Device{
		DeviceID:            "device_test",
		PlatformIdentityRef: "ios:device",
		Platform:            "ios",
		PreparationID:       "prepare_test",
		SessionID:           "old-session",
		NativeSequence:      42,
	}
}

func TestReplacePreparedSessionResetsSequenceAndCapabilities(t *testing.T) {
	a := New(nil)
	device := preparedDevice()
	a.prepared[device.DeviceID] = preparedSession{Device: device}
	hello := contracts.NativeHello{
		DeviceID: device.DeviceID,
		Platform: device.Platform,
		Session:  contracts.NativeExecutionStatus{SessionID: "new-session", State: "idle"},
		Capabilities: map[string]contracts.Capability{
			"observe": {Operation: "observe", Status: "available", Basis: "native", ProtocolVersion: contracts.NativeProtocolVersion, CertaintyMode: "native_rpc"},
		},
	}
	replaced, err := a.ReplacePreparedSession(device, hello)
	if err != nil {
		t.Fatalf("replace prepared session: %v", err)
	}
	if replaced.SessionID != "new-session" {
		t.Fatalf("expected new session, got %q", replaced.SessionID)
	}
	if replaced.NativeSequence != 0 {
		t.Fatalf("expected reset sequence, got %d", replaced.NativeSequence)
	}
	if replaced.Capabilities["observe"].Status != "available" {
		t.Fatalf("expected native observe capability, got %#v", replaced.Capabilities["observe"])
	}
	if replaced.Capabilities["install"].Status != "available" {
		t.Fatalf("expected runtime install capability to be retained, got %#v", replaced.Capabilities["install"])
	}
	sequence, err := a.NextNativeSequence(device.DeviceID)
	if err != nil {
		t.Fatalf("next sequence: %v", err)
	}
	if sequence != "1" {
		t.Fatalf("expected sequence to restart at 1, got %q", sequence)
	}
}

func TestReplacePreparedSessionRejectsMismatchedRecovery(t *testing.T) {
	cases := []struct {
		name     string
		prepared contracts.Device
		device   contracts.Device
		hello    contracts.NativeHello
		code     string
	}{
		{
			name:   "missing prepared device",
			device: preparedDevice(),
			hello:  contracts.NativeHello{Platform: "ios", Session: contracts.NativeExecutionStatus{SessionID: "new", State: "idle"}},
			code:   "DEVICE_NOT_PREPARED",
		},
		{
			name:     "preparation changed",
			prepared: preparedDevice(),
			device:   func() contracts.Device { d := preparedDevice(); d.PreparationID = "other"; return d }(),
			hello:    contracts.NativeHello{Platform: "ios", Session: contracts.NativeExecutionStatus{SessionID: "new", State: "idle"}},
			code:     "NATIVE_SESSION_RECOVERY_INVALID",
		},
		{
			name:     "session not idle",
			prepared: preparedDevice(),
			device:   preparedDevice(),
			hello:    contracts.NativeHello{Platform: "ios", Session: contracts.NativeExecutionStatus{SessionID: "new", State: "running"}},
			code:     "NATIVE_SESSION_RECOVERY_INVALID",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := New(nil)
			if tc.prepared.DeviceID != "" {
				a.prepared[tc.prepared.DeviceID] = preparedSession{Device: tc.prepared}
			}
			_, err := a.ReplacePreparedSession(tc.device, tc.hello)
			if err == nil {
				t.Fatalf("expected %s", tc.code)
			}
			if !strings.HasPrefix(err.Error(), tc.code) {
				t.Fatalf("expected %s, got %v", tc.code, err)
			}
		})
	}
}
