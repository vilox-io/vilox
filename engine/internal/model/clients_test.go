package model

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestModelRequestsReuseConnectionAndConfigurationRetiresIt(t *testing.T) {
	g, workspace := setupModel(t)
	var connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		finishResponse(w)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.Start()
	defer server.Close()
	config := boundaryConfig(workspace, server.URL)
	for range 5 {
		if err := decide(g, workspace, config, nil, "current target"); err != nil {
			t.Fatal(err)
		}
	}
	if got := connections.Load(); got != 1 {
		t.Fatalf("five model calls opened %d connections", got)
	}
	updated := config
	updated.Model = "updated"
	_, err := g.Configure(context.Background(), workspace, connectionParams(0, []Config{updated}, map[string]string{"generate": updated.ConnectionID}))
	if err != nil {
		t.Fatal(err)
	}
	if err := decide(g, workspace, updated, nil, "next target"); err != nil {
		t.Fatal(err)
	}
	if got := connections.Load(); got != 2 {
		t.Fatalf("configuration did not retire its old connection: %d", got)
	}
	g.Close()
	if err := decide(g, workspace, updated, nil, "after shutdown"); err == nil || err.Error() != "MODEL_GATEWAY_CLOSED" {
		t.Fatalf("closed gateway accepted a request: %v", err)
	}
	if got := connections.Load(); got != 2 {
		t.Fatalf("shutdown opened another connection: %d", got)
	}
}
