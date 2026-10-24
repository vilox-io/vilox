package runtimecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/localipc"
)

func TestReuseNeedsNoBundledPayloadButNewLaunchRequiresInstallation(t *testing.T) {
	base, err := os.MkdirTemp("/tmp", "vilox-reuse-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	paths := Paths{Root: filepath.Join(base, "registry")}
	l := Launch{Paths: paths, State: filepath.Join(base, "state")}
	if _, err = l.EnsureStarted(context.Background()); err == nil || err.Error() != "RUNTIME_NOT_INSTALLED" {
		t.Fatal("implicit development/cache launch allowed", err)
	}
	instance := Instance{RuntimeID: "running", StoreID: "same-store", StateRoot: l.State, OperatorSocket: filepath.Join(base, "operator.sock"), Phase: "ready", ProtocolVersion: contracts.ProtocolVersion, SchemaHash: contracts.SchemaHash}
	if err = paths.Write("instance", instance); err != nil {
		t.Fatal(err)
	}
	listener, err := localipc.Listen(instance.OperatorSocket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request contracts.APIRequest
		if json.NewDecoder(r.Body).Decode(&request) != nil || request.Method != "engine.status" {
			http.Error(w, "unexpected operation", 400)
			return
		}
		json.NewEncoder(w).Encode(contracts.APIResponse{Result: Status{Instance: instance}})
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	defer func() {
		server.Close()
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	status, err := l.EnsureStarted(context.Background())
	if err != nil || status.RuntimeID != instance.RuntimeID {
		t.Fatal("running instance was replaced or required a local bundle", status, err)
	}
	if _, err = l.Recover(context.Background(), instance.RuntimeID, ""); err == nil || err.Error() != "RUNTIME_IN_USE" {
		t.Fatal("explicit recovery replaced a reachable Engine", err)
	}
}
