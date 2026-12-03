package api

import (
	"errors"
	"testing"
)

// netplane's Mac command stub is package-private, so these tests cover the
// branch selection rather than opening a real 9100 session and changing the
// Mac system proxy.
func TestNetworkOpenWithoutListenAddressUsesDeviceSession(t *testing.T) {
	deviceCalled, macCalled := false, false
	sessionID, err := networkOpenSession("device_test",
		func() (string, error) { deviceCalled = true; return "session_device", nil },
		func() (string, error) { macCalled = true; return "session_mac", nil })
	if err != nil {
		t.Fatal(err)
	}
	if !deviceCalled || macCalled {
		t.Fatalf("device called = %v, mac called = %v", deviceCalled, macCalled)
	}
	if sessionID != "session_device" {
		t.Fatalf("session = %q, want session_device", sessionID)
	}
}

func TestNetworkOpenWithoutListenAddressUsesMacProxySession(t *testing.T) {
	deviceCalled, macCalled := false, false
	sessionID, err := networkOpenSession("",
		func() (string, error) { deviceCalled = true; return "session_device", nil },
		func() (string, error) { macCalled = true; return "session_mac", nil })
	if err != nil {
		t.Fatal(err)
	}
	if deviceCalled || !macCalled {
		t.Fatalf("device called = %v, mac called = %v", deviceCalled, macCalled)
	}
	if sessionID != "session_mac" {
		t.Fatalf("session = %q, want session_mac", sessionID)
	}
}

func TestNetworkOpenWithoutListenAddressReturnsOpenError(t *testing.T) {
	want := errors.New("open failed")
	_, err := networkOpenSession("device_test",
		func() (string, error) { return "", want },
		func() (string, error) { return "session_mac", nil })
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}
