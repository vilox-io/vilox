package store

import (
	"errors"
	"testing"
)

func TestDeviceStreamPortAdmissionIsAtomicAcrossWorkspaces(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.EnsureDeviceRoutePortIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	put := func(id, ws, address, state string) error {
		return s.Put(t.Context(), "device_stream", id, ws, map[string]any{"hostAddress": address, "state": state})
	}
	if err := put("a", "w", "127.0.0.1:12345", "planned"); err != nil {
		t.Fatal(err)
	}
	if err := put("b", "other", "127.0.0.1:12345", "planned"); !errors.Is(DeviceRoutePortError(err), ErrDeviceRoutePortBusy) {
		t.Fatalf("duplicate admitted: %v", err)
	}
	if err := put("a", "w", "127.0.0.1:12345", "unresolved"); err != nil {
		t.Fatal(err)
	}
	if err := put("b", "other", "127.0.0.1:12345", "ready"); err == nil {
		t.Fatal("unknown owner discarded")
	}
	if err := put("a", "w", "127.0.0.1:12345", "closed"); err != nil {
		t.Fatal(err)
	}
	if err := put("b", "other", "127.0.0.1:12345", "ready"); err != nil {
		t.Fatal(err)
	}
}
