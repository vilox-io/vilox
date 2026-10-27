package netplane

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func TestShutdownPreservesOfflineRouteWithoutKeepingLocalHostAlive(t *testing.T) {
	n, session, device, probe := routeNet(t)
	route := prepareDirect(t, n, session, device)
	probe.closing = func() error { return errors.New("DEVICE_OFFLINE") }
	if err := n.Close(); err != nil {
		t.Fatal("closed local producers were blocked by remote cleanup", err)
	}
	connection, err := net.DialTimeout("tcp", session.Address, time.Second)
	if err == nil {
		connection.Close()
		t.Fatal("proxy listener survived shutdown")
	}
	var stored contracts.ProxyRoute
	if _, err := n.DB.Get(context.Background(), "proxy_route", route.RouteID, &stored); err != nil || stored.State != "unresolved" {
		t.Fatal("offline route was falsely closed", stored, err)
	}
	var closure contracts.ResourceClosure
	if _, err := n.DB.Get(context.Background(), "closure", route.ResourceID, &closure); err != nil || closure.Status != "unresolved" {
		t.Fatal("remote obligation was lost", closure, err)
	}
	if err := n.Close(); err != nil || probe.closes.Load() != 1 {
		t.Fatal("host closure retried the unresolved remote operation", err, probe.closes.Load())
	}
}

func TestShutdownProofRejectsOpenAdmissionAndAcceptedWork(t *testing.T) {
	n := setupNet(t)
	n.mu.Lock()
	err := n.shutdownErrorLocked()
	n.mu.Unlock()
	if err == nil {
		t.Fatal("open network admission was treated as stopped")
	}
	session := openMock(t, n, "body")
	n.mu.Lock()
	listener := n.listeners[session.SessionID]
	binding := listener.current
	if !binding.enter() {
		t.Fatal("expected an admitted producer")
	}
	n.mu.Unlock()
	defer binding.Active.Add(-1)
	if err := n.Close(); err == nil {
		t.Fatal("accepted producer disappeared from shutdown accounting")
	}
}
