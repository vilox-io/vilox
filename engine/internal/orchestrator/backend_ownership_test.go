package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestUnknownBackendEffectRetainsVerdictWithoutRetainingRetiredDeviceControl(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	keys := privacy.NewMemoryKeys()
	priv := privacy.New(keys)
	ev, err := evidence.New(s, priv)
	if err != nil {
		t.Fatal(err)
	}
	provider, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer provider.Close()
	authority := authority.New(s, ev, priv, []providers.Provider{provider})
	if _, err = authority.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = authority.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	owner, err := authority.Acquire(ctx, "w", "fake-device", "run", "run")
	if err != nil {
		t.Fatal(err)
	}
	o := New(s, authority, authz.New(s, keys), ev, nil, nil, priv)
	run := contracts.Run{RunID: "run", WorkspaceID: "w", DefinitionHash: "d", DeviceIDs: []string{owner.DeviceID}, Lifecycle: "running"}
	if err = s.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	attempt := contracts.Attempt{AttemptID: "a", RunID: run.RunID, DeviceID: owner.DeviceID, DefinitionHash: "d", Lifecycle: "running", EvidenceComplete: true}
	if err = o.registerAttempt(ctx, run, attempt); err != nil {
		t.Fatal(err)
	}
	accepted := make(chan struct{})
	respond := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		r.Body.Close()
		close(accepted)
		<-respond
		io.WriteString(w, `{"created":true}`)
	}))
	defer server.Close()
	defer close(respond)
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := o.backend(requestCtx, contracts.Workspace{WorkspaceID: "w", BackendOrigins: []string{server.URL}}, attempt, map[string]any{"method": "POST", "path": "/fixture", "body": map[string]any{"name": "owned-fixture"}})
		finished <- err
	}()
	select {
	case <-accepted:
	case <-time.After(time.Second):
		t.Fatal("backend request did not reach the fixture")
	}
	cancel()
	select {
	case err = <-finished:
		if err == nil {
			t.Fatal("lost mutation response claimed success")
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled local request did not retire")
	}
	if err = authority.Release(ctx, "w", owner.HoldID); err == nil {
		t.Fatal("live attempt and execution loop lost ownership")
	}
	if err = o.retireAttemptOperations(ctx, "w", attempt); err != nil {
		t.Fatal(err)
	}
	if err = o.retireDeviceExecution(ctx, "w", owner); err != nil {
		t.Fatal(err)
	}
	if err = authority.Release(ctx, "w", owner.HoldID); err != nil {
		t.Fatal("remote uncertainty became a permanent device lock", err)
	}
	rows, err := s.List(ctx, "closure", "w")
	if err != nil {
		t.Fatal(err)
	}
	unknown, closedTransport := false, false
	for _, raw := range rows {
		var resource contracts.ResourceClosure
		if err = json.Unmarshal(raw, &resource); err != nil {
			t.Fatal(err)
		}
		if resource.OwnerID == attempt.AttemptID {
			attempt.Cleanup = append(attempt.Cleanup, resource)
		}
		if resource.Kind == "backend_effect" {
			unknown = resource.Status == "unresolved" && !resource.Critical && resource.RequiredForVerdict
		}
		if resource.Kind == "backend_transport" {
			closedTransport = resource.Status == "closed" && resource.Critical && resource.ProofRef != ""
		}
	}
	attempt.Lifecycle = "completed"
	if !unknown || !closedTransport || Verdict(attempt).Headline != "undetermined" {
		t.Fatal("remote fixture effect or local producer fact was lost", attempt.Cleanup, Verdict(attempt))
	}
}
