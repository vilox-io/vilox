package runtimecontrol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestPendingSnapshotTruncationRemainsVisibleOffline(t *testing.T) {
	ctx := context.Background()
	resources := make([]Resource, 1001)
	for i := range resources {
		resources[i] = Resource{Kind: "closure", ID: fmt.Sprintf("closure-%04d", i), WorkspaceID: "workspace"}
	}
	c := lifecycleFixture(t, func(context.Context) ([]Resource, error) { return resources, nil })
	c.instance.StateRoot = filepath.Join(t.TempDir(), "state")
	c.instance.ProtocolVersion = contracts.ProtocolVersion
	c.instance.SchemaHash = contracts.SchemaHash
	if err := c.RecordPendingResources(resources); err != nil {
		t.Fatal(err)
	}
	if err := c.Stopped(nil); err != nil {
		t.Fatal(err)
	}
	status, err := (Launch{Paths: c.paths, State: c.instance.StateRoot}).ReadStatus(ctx)
	if err != nil || status.Phase != "stopped" || !status.PendingResourcesTruncated || !reflect.DeepEqual(status.PendingResources, resources[:1000]) {
		t.Fatal("offline snapshot hid its truncation", len(status.PendingResources), status.PendingResourcesTruncated, err)
	}
	if err = c.RecordPendingResources(resources[:1]); err != nil {
		t.Fatal(err)
	}
	if c.instance.PendingResourcesTruncated {
		t.Fatal("new complete snapshot retained an obsolete truncation marker")
	}
}

func TestDrainPreservesUnknownResourcesForOfflineStatusAndRestart(t *testing.T) {
	ctx := context.Background()
	state := filepath.Join(t.TempDir(), "state")
	db, err := store.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	device := contracts.Device{DeviceID: "device", Platform: "harmony", Kind: "simulator", PreparationID: "prepare", HoldID: "hold", Fenced: true, Readiness: map[string]contracts.Readiness{}}
	input := contracts.NativeInput{InputID: "original", DeviceID: device.DeviceID, OwnerID: "manual", StudioState: "dispatching", Settlement: "unknown_maybe_dispatched"}
	hold := contracts.Hold{HoldID: device.HoldID, DeviceID: device.DeviceID, WorkspaceID: "workspace", OwnerKind: "manual", OwnerID: "manual", State: "needs_attention"}
	preparation := contracts.PreparationRecord{PreparationID: "prepare", DeviceID: device.DeviceID, WorkspaceID: "workspace", State: "needs_attention", Steps: []contracts.PreparationStep{{StepID: "install", Kind: "install", State: "unknown"}}}
	docs := []store.Doc{{Kind: "device", ID: device.DeviceID, Value: device}, {Kind: "input", ID: input.InputID, Workspace: "workspace", Value: input}, {Kind: "hold", ID: hold.HoldID, Workspace: "workspace", Value: hold}, {Kind: "preparation", ID: preparation.PreparationID, Workspace: "workspace", Value: preparation}}
	for _, kind := range []string{"harmony_main_installation", "private_material", "private_test_material"} {
		resource := contracts.ResourceClosure{ResourceID: "prepare:" + kind, Kind: kind, OwnerID: preparation.PreparationID, OwnerScope: "studio", DeviceID: device.DeviceID, Critical: true, Status: "unresolved", Reason: "original outcome unconfirmed"}
		preparation.Resources = append(preparation.Resources, resource)
		docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: "workspace", Value: resource})
	}
	docs[3].Value = preparation
	if err = db.Batch(ctx, docs, "test.original_unknown", "prepare", nil); err != nil {
		t.Fatal(err)
	}
	material := filepath.Join(state, "original-install-material.hap")
	materialBytes := []byte("retained original recovery material")
	if err = os.WriteFile(material, materialBytes, 0600); err != nil {
		t.Fatal(err)
	}
	before := map[string]json.RawMessage{}
	for _, doc := range docs[1:] {
		var value json.RawMessage
		if _, err = db.Get(ctx, doc.Kind, doc.ID, &value); err != nil {
			t.Fatal(err)
		}
		before[doc.Kind+"/"+doc.ID] = value
	}
	inventory := func(ctx context.Context) ([]Resource, error) {
		rows, err := db.LiveRuntimeResources(ctx)
		out := []Resource{}
		for _, row := range rows {
			out = append(out, Resource{Kind: row.Kind, ID: row.ID, WorkspaceID: row.Workspace})
		}
		return out, err
	}
	paths := Paths{Root: filepath.Join(t.TempDir(), "runtime")}
	instance := Instance{RuntimeID: "stopping", StoreID: "same-store", StateRoot: state, ProtocolVersion: contracts.ProtocolVersion, SchemaHash: contracts.SchemaHash}
	c, err := NewLifecycle(paths, instance, inventory)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := paths.Lock(ctx, "engine", false)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	exited := make(chan error, 1)
	c.SetShutdown(func(context.Context) error {
		return authority.New(db, nil, nil).CheckShutdown()
	}, func() { exited <- errors.Join(c.Stopped(nil), lock.Close()) })
	if _, err = c.Stop(ctx, instance.RuntimeID, false); err == nil || err.Error() != "ENGINE_BUSY" {
		t.Fatal("ordinary stop ignored pending owners", err)
	}
	receipt, err := c.Stop(ctx, instance.RuntimeID, true)
	if err != nil {
		t.Fatal(err)
	}
	c.StartStop()
	select {
	case err = <-exited:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("closed host could not stop with durable recovery obligations")
	}
	status, err := (Launch{Paths: paths, State: state}).ReadStatus(ctx)
	if err != nil || status.Phase != "stopped" || status.ShutdownID != receipt.ShutdownID || status.StoreID != instance.StoreID || !reflect.DeepEqual(status.PendingResources, receipt.Resources) {
		t.Fatal("offline status lost stopped instance or pending resources", status, err)
	}
	source := filepath.Join(t.TempDir(), "candidate")
	installFixture(t, source, "new-build")
	if _, err = paths.Install(ctx, source); err != nil {
		t.Fatal("durable unknown blocked upgrade after real lock release", err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	// No provider exists in this new authority: recovery cannot dispatch native IO.
	restarted := authority.New(db, nil, nil)
	if err = restarted.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	current, err := restarted.Device(ctx, device.DeviceID)
	if err != nil || !current.Fenced || current.HoldID != hold.HoldID || current.PreparationID != preparation.PreparationID {
		t.Fatal("restart cleared the original fence or owner", current, err)
	}
	if _, err = restarted.Acquire(ctx, "workspace", device.DeviceID, "new-owner", "manual"); err == nil {
		t.Fatal("restart admitted a new owner over an unknown input")
	}
	for _, doc := range docs[1:] {
		var value json.RawMessage
		if _, err = db.Get(ctx, doc.Kind, doc.ID, &value); err != nil || !bytes.Equal(before[doc.Kind+"/"+doc.ID], value) {
			t.Fatal("stop or recovery rewrote original outcome/owner/closure", doc.Kind, doc.ID, err)
		}
	}
	if actual, err := os.ReadFile(material); err != nil || !bytes.Equal(actual, materialBytes) {
		t.Fatal("stop or upgrade removed recovery material", err)
	}
}

func TestDrainRejectsInventoryFailureAfterClosingServices(t *testing.T) {
	closed := false
	c := lifecycleFixture(t, func(context.Context) ([]Resource, error) {
		if closed {
			return nil, errors.New("inventory unreadable")
		}
		return []Resource{}, nil
	})
	exited := make(chan struct{}, 1)
	c.SetShutdown(func(context.Context) error { closed = true; return nil }, func() { exited <- struct{}{} })
	if _, err := c.Stop(context.Background(), "exact-runtime", true); err != nil {
		t.Fatal(err)
	}
	c.StartStop()
	waitShutdownAttention(t, c)
	select {
	case <-exited:
		t.Fatal("unreadable inventory was treated as inherited history")
	default:
	}
}

func waitShutdownAttention(t *testing.T, c *Lifecycle) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		c.mu.Lock()
		phase := c.instance.Phase
		c.mu.Unlock()
		if phase == "needs_attention" {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("failed shutdown did not retain needs_attention")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestStopReceiptWriteFailureCannotDeclareStopped(t *testing.T) {
	for _, stage := range []string{"pending", "final"} {
		t.Run(stage, func(t *testing.T) {
			c := lifecycleFixture(t, nil)
			blockReceipt := func() {
				if err := os.Remove(filepath.Join(c.paths.Root, "instance.json")); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(c.paths.Root, "instance.json"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if stage == "final" {
				blockReceipt()
				if err := c.Stopped(nil); err == nil {
					t.Fatal("unwritten stopped receipt reported success")
				}
				status, _ := c.Status(context.Background())
				if status.Phase == "stopped" {
					t.Fatal("unwritten stopped receipt advertised stopped")
				}
				return
			}
			exited := make(chan struct{}, 1)
			c.SetShutdown(func(context.Context) error { return nil }, func() { exited <- struct{}{} })
			if _, err := c.Stop(context.Background(), "exact-runtime", true); err != nil {
				t.Fatal(err)
			}
			blockReceipt()
			c.StartStop()
			waitShutdownAttention(t, c)
			select {
			case <-exited:
				t.Fatal("exit occurred before durable pending receipt")
			default:
			}
		})
	}
}
