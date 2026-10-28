package api

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/runtimecontrol"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOperatorLifecycleAndRestrictedSocketCannotAcquireOperator(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	base, err := os.MkdirTemp("/tmp", "vilox-runtime-api-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	s := &Server{Store: db, Auth: authz.New(db), Socket: filepath.Join(base, "r"), OperatorSocket: filepath.Join(base, "o")}
	s.Runtime, err = runtimecontrol.NewLifecycle(runtimecontrol.Paths{Root: filepath.Join(base, "registry")}, runtimecontrol.Instance{RuntimeID: "exact", StoreID: "store", ProtocolVersion: contracts.ProtocolVersion, SchemaHash: contracts.SchemaHash}, s.RuntimeResources)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	closing, release, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
	s.Runtime.SetShutdown(func(ctx context.Context) error {
		close(closing)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, func() { close(exited) })
	defer func() {
		close(release)
		select {
		case <-exited:
		case <-time.After(3 * time.Second):
			t.Error("shutdown callback did not retire")
		}
	}()
	done := make(chan error, 1)
	ready := make(chan struct{})
	go func() { done <- s.Serve(ctx, func() error { close(ready); return nil }) }()
	<-ready
	operator := client.New(s.OperatorSocket, "")
	id := client.RequestID()
	callStop := func() ([]byte, error) {
		body, _ := json.Marshal(contracts.APIRequest{Method: "engine.stop", RequestID: id, Params: map[string]any{"expectedRuntimeId": "exact"}})
		r, _ := http.NewRequestWithContext(ctx, "POST", "http://vilox/rpc", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		response, err := operator.HTTP.Do(r)
		if err != nil {
			return nil, err
		}
		defer response.Body.Close()
		var envelope contracts.APIResponse
		if err = json.NewDecoder(response.Body).Decode(&envelope); err != nil {
			return nil, err
		}
		if envelope.Error.Code != "" {
			return nil, errors.New(envelope.Error.Code)
		}
		return json.Marshal(envelope.Result)
	}
	first, err := callStop()
	if err != nil {
		t.Fatal(err)
	}
	second, err := callStop()
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal(string(first), string(second), err)
	}
	select {
	case <-closing:
	case <-time.After(3 * time.Second):
		t.Fatal("domain service closure did not start")
	}
	for _, method := range []string{"engine.status", "engine.shutdownStatus"} {
		state, err := s.Runtime.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		params := map[string]any{}
		if method == "engine.shutdownStatus" {
			params["shutdownId"] = state.ShutdownID
		}
		if _, err := operator.Call(ctx, method, "", params); err != nil {
			t.Fatal("lifecycle status unavailable during final closure", method, err)
		}
	}
	if _, err := operator.Call(ctx, "workspace.list", "", map[string]any{}); err == nil || err.Error() != "ENGINE_CLOSING" {
		t.Fatal("domain request entered final service closure", err)
	}
	if _, err = client.New(s.Socket, "").Call(ctx, "engine.status", "", map[string]any{}); err == nil {
		t.Fatal("restricted socket acquired operator authority")
	}
	if _, err = client.New(s.OperatorSocket, "unrelated").Call(ctx, "engine.status", "", map[string]any{}); err == nil {
		t.Fatal("operator socket accepted bearer identity")
	}
	cancel()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}
func TestClosingAdmissionUsesActualContractMethods(t *testing.T) {
	for _, method := range []string{"manual.close", "device.closePreparationResources", "network.close", "device.app.releaseUnknown"} {
		if _, ok := contracts.Methods[method]; !ok || !closureMethod(method) {
			t.Fatal(method)
		}
	}
	if closureMethod("manual.input") || closureMethod("run.start") || closureMethod("device.resetExecution") {
		t.Fatal("new work treated as resource closure")
	}
}

func TestEndedCaptureReleasesRuntimeButIdleActiveCaptureKeepsItAlive(t *testing.T) {
	s, token := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	s.Net = netplane.New(s.Store, s.Evidence)
	t.Cleanup(func() { _ = s.Net.Close() })
	status, response := request(t, s, token, "network.open", "w", client.RequestID(), map[string]any{"listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1"})
	if status != 200 || response.Error.Code != "" {
		t.Fatal(status, response.Error)
	}
	raw, err := json.Marshal(response.Result)
	var session contracts.NetworkSession
	if err != nil || contracts.DecodeJSON(raw, &session) != nil {
		t.Fatal("invalid actual open response", string(raw), err)
	}
	resources, err := s.RuntimeResources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, resource := range resources {
		found = found || resource.Kind == "network_session" && resource.ID == session.SessionID
	}
	if !found {
		t.Fatal("zero-request active capture cannot permit idle exit", resources)
	}
	status, response = request(t, s, token, "network.close", "w", client.RequestID(), map[string]any{"sessionId": session.SessionID})
	if status != 200 || response.Error.Code != "" {
		t.Fatal(status, response.Error)
	}
	resources, err = s.RuntimeResources(ctx)
	if err != nil || len(resources) != 0 {
		t.Fatal("actual session close retained a phantom runtime resource", resources, err)
	}
	lifecycle, err := runtimecontrol.NewLifecycle(runtimecontrol.Paths{Root: filepath.Join(t.TempDir(), "runtime")}, runtimecontrol.Instance{RuntimeID: "closed-capture", StoreID: "store"}, s.RuntimeResources)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lifecycle.Stop(ctx, "closed-capture", false); err != nil {
		t.Fatal("closed capture still prevents an ordinary Engine stop", err)
	}
}
