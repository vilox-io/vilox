package api

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

func snapshotManualFacts(t *testing.T, server *Server, principal authz.Principal, workspace string) (map[string]any, []contracts.Hold) {
	t.Helper()
	value, err := server.snapshot(context.Background(), principal, workspace, studioSnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := value.(map[string]any)
	holds, ok := snapshot["manualHolds"].([]contracts.Hold)
	if !ok {
		t.Fatal("manualHolds missing or not an array", snapshot)
	}
	return snapshot, holds
}

func TestManualSnapshotReturnsOnlyMatchingPrincipalWorkspaceAndCurrentOwner(t *testing.T) {
	server, token := testAPI(t)
	ctx := context.Background()
	principal, err := server.Auth.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	for _, workspace := range []string{"one", "two"} {
		if err = server.Store.Put(ctx, "workspace", workspace, workspace, contracts.Workspace{WorkspaceID: workspace, Policy: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
	}
	for index, entry := range []struct{ state, kind, owner, workspace, current string }{
		{"active", "manual", principal.ID, "one", ""},
		{"offline_hold", "manual", principal.ID, "one", ""},
		{"needs_attention", "manual", principal.ID, "one", ""},
		{"active", "manual", "another-desktop", "one", ""},
		{"active", "run", principal.ID, "one", ""},
		{"released", "manual", principal.ID, "one", ""},
		{"expiring", "manual", principal.ID, "one", ""},
		{"active", "manual", principal.ID, "one", "replacement"},
		{"active", "manual", principal.ID, "two", ""},
	} {
		id := fmt.Sprintf("hold-%d", index)
		device := fmt.Sprintf("device-%d", index)
		current := entry.current
		if current == "" {
			current = id
		} else {
			if err = server.Store.Put(ctx, "hold", current, entry.workspace, contracts.Hold{HoldID: current, DeviceID: device, WorkspaceID: entry.workspace, OwnerKind: "run", State: "active"}); err != nil {
				t.Fatal(err)
			}
		}
		h := contracts.Hold{HoldID: id, DeviceID: device, WorkspaceID: entry.workspace, OwnerID: "owner-" + id, OwnerKind: entry.kind, PrincipalID: entry.owner, State: entry.state, ExpiresAt: time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)}
		if err = server.Store.Batch(ctx, []store.Doc{{Kind: "hold", ID: id, Workspace: entry.workspace, Value: h}, {Kind: "device", ID: device, Value: contracts.Device{DeviceID: device, HoldID: current, Fenced: entry.state == "needs_attention"}}}, "test.owner", id, nil); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, holds := snapshotManualFacts(t, server, principal, "one")
	if len(holds) != 3 {
		t.Fatal(holds)
	}
	for index, h := range holds {
		if h.HoldID != fmt.Sprintf("hold-%d", index) || h.PrincipalID != principal.ID || h.WorkspaceID != "one" {
			t.Fatal(h)
		}
	}
	if snapshot["asOf"] == "0" || snapshot["schemaHash"] != contracts.SchemaHash {
		t.Fatal(snapshot["asOf"])
	}
	_, none := snapshotManualFacts(t, server, principal, "")
	if len(none) != 0 {
		t.Fatal(none)
	}
	readonly := principal
	readonly.Scopes = []string{"view"}
	_, none = snapshotManualFacts(t, server, readonly, "one")
	if len(none) != 0 {
		t.Fatal("view scope exposed control owner", none)
	}
	scoped := principal
	scoped.Workspaces = []string{"two"}
	_, none = snapshotManualFacts(t, server, scoped, "one")
	if len(none) != 0 {
		t.Fatal("workspace scope ignored", none)
	}
}

func TestManualSnapshotOwnerFactsMatchDeviceInSameReadTransaction(t *testing.T) {
	server, token := testAPI(t)
	ctx := context.Background()
	principal, err := server.Auth.Authenticate(ctx, "Bearer "+token)
	if err != nil {
		t.Fatal(err)
	}
	if err = server.Store.Put(ctx, "workspace", "one", "one", contracts.Workspace{WorkspaceID: "one", Policy: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		h := contracts.Hold{HoldID: id, DeviceID: "device", WorkspaceID: "one", OwnerKind: "manual", PrincipalID: principal.ID, State: "active"}
		if err = server.Store.Put(ctx, "hold", id, "one", h); err != nil {
			t.Fatal(err)
		}
	}
	if err = server.Store.Put(ctx, "device", "device", "", contracts.Device{DeviceID: "device", HoldID: "first"}); err != nil {
		t.Fatal(err)
	}
	errors := make(chan error, 1)
	var writers sync.WaitGroup
	writers.Add(1)
	go func() {
		defer writers.Done()
		for i := 0; i < 80; i++ {
			id := []string{"first", "second"}[i%2]
			if e := server.Store.Put(ctx, "device", "device", "", contracts.Device{DeviceID: "device", HoldID: id}); e != nil {
				errors <- e
				return
			}
		}
	}()
	for i := 0; i < 80; i++ {
		snapshot, holds := snapshotManualFacts(t, server, principal, "one")
		if len(holds) != 1 {
			t.Fatal(holds)
		}
		raw := snapshot["devices"].([]json.RawMessage)
		var d contracts.Device
		if err = json.Unmarshal(raw[0], &d); err != nil {
			t.Fatal(err)
		}
		if holds[0].HoldID != d.HoldID {
			t.Fatal("torn ownership snapshot", holds, d)
		}
	}
	writers.Wait()
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}
}
