package netplane

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestDevicePort(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		identity string
		want     int
	}{
		{"a", 9101},
		{"b", 9102},
		{"a", 9101},
	} {
		got, err := DevicePort(dir, tc.identity)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Fatalf("DevicePort(%q) = %d, want %d", tc.identity, got, tc.want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, devicePortsFile)); err != nil {
		t.Fatal(err)
	}
}

func TestListenerDecryptsBindingHosts(t *testing.T) {
	l := &listener{decryptHosts: []string{}}
	b := &runtimeBinding{environment: &networkEnvironment{hosts: map[string]netip.Addr{"lab.vilox.test": netip.MustParseAddr("127.0.0.1")}}, Rules: []Rule{{ID: "r", Host: "app.bilibili.com", Action: "mock"}}}
	n := New(nil, nil)
	if !n.listenerDecrypts(l, b, "lab.vilox.test") {
		t.Fatal("expected pinned host to decrypt")
	}
	if !n.listenerDecrypts(l, b, "APP.bilibili.com.") {
		t.Fatal("expected mock host to decrypt")
	}
	if n.listenerDecrypts(l, b, "other.test") {
		t.Fatal("expected unrelated host to pass through")
	}
}
