package netplane

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func TestListenerDecrypts(t *testing.T) {
	if !(&listener{}).decrypts("a.test") {
		t.Fatal("nil decryptHosts must decrypt every host")
	}
	l := &listener{decryptHosts: []string{"*.bilibili.com", "exact.test"}}
	for _, host := range []string{"app.bilibili.com", "bilibili.com", "Exact.test."} {
		if !l.decrypts(host) {
			t.Fatalf("decrypts(%q) = false, want true", host)
		}
	}
	for _, host := range []string{"evilbilibili.com", "other.test"} {
		if l.decrypts(host) {
			t.Fatalf("decrypts(%q) = true, want false", host)
		}
	}
	empty := &listener{decryptHosts: []string{}}
	if empty.decrypts("a.test") {
		t.Fatal("empty decryptHosts must decrypt no host")
	}
}

func TestDialTunnelDirect(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		io.Copy(conn, conn)
	}()
	t.Cleanup(func() {
		systemProxyCache.Lock()
		systemProxyCache.loaded = false
		systemProxyCache.loadedAt = time.Time{}
		systemProxyCache.policy = systemProxyPolicy{}
		systemProxyCache.Unlock()
	})
	systemProxyCache.Lock()
	systemProxyCache.loaded = true
	systemProxyCache.loadedAt = time.Now()
	systemProxyCache.policy = systemProxyPolicy{}
	systemProxyCache.Unlock()
	conn, err := dialTunnel(context.Background(), ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 4)
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "ping" {
		t.Fatalf("read %q, want %q", got, "ping")
	}
}
