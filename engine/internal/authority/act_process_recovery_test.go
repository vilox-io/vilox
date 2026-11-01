package authority

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// This subprocess reconnects only to the loopback HTTP fixture. It reads the
// real SQLite dispatch history and runs the production startup/reconciliation
// path; no platform tool, simulator or device is opened.
func TestActRecoveryChildProcess(t *testing.T) {
	root := os.Getenv("VILOX_ACT_RECOVERY_CHILD_ROOT")
	if root == "" {
		return
	}
	ctx := context.Background()
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	var device contracts.Device
	if _, err := db.Get(ctx, "device", "fake-device", &device); err != nil {
		t.Fatal(err)
	}
	registry := providers.NewRegistry()
	agent, err := providers.NewAgent(os.Getenv("VILOX_ACT_RECOVERY_CHILD_ENDPOINT"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { agent.Close(ctx) })
	if err := registry.Bind(device, agent); err != nil {
		t.Fatal(err)
	}
	a := New(db, ev, []providers.Provider{&providers.PlatformProvider{Name: device.Platform, Registry: registry}})
	if err := a.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	proof, err := a.ReconcileInput(ctx, "w", "raw-act-owner", "process-unknown", 0)
	if err != nil || proof.Status != "resolved" || proof.Result == nil || proof.Result.Effect != "applied" {
		t.Fatal(proof, err)
	}
	raw, err := json.Marshal(proof)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "recovered-proof.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestActLostReplyReconcilesInAnIndependentEngineProcess(t *testing.T) {
	a, p, h := rawActFixture(t, func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActRequest) {
		connection, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = connection.Close()
	})
	p.query = func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActQuery) {
		if q.ActionID != "process-unknown" || q.SessionID != h.SessionID {
			t.Error("recovery borrowed another ledger identity", q)
		}
		_ = json.NewEncoder(w).Encode(contracts.NativeActQueryResult{ActionID: q.ActionID, Status: "finished", Result: rawActReply(contracts.NativeActRequest{ActionID: q.ActionID, SessionID: q.SessionID}, "applied", "")})
	}
	original, err := a.Input(context.Background(), "w", h.HoldID, "", "process-unknown", "act", rawActParams(30000), "")
	if err == nil || original.Settlement != "interrupted" {
		t.Fatal(original, err)
	}
	root := a.Store.Root
	if err := a.Store.Close(); err != nil {
		t.Fatal(err)
	}
	process := exec.Command(os.Args[0], "-test.run=^TestActRecoveryChildProcess$", "-test.count=1")
	process.Env = append(os.Environ(), "VILOX_ACT_RECOVERY_CHILD_ROOT="+root, "VILOX_ACT_RECOVERY_CHILD_ENDPOINT="+p.endpoint)
	if output, err := process.CombinedOutput(); err != nil {
		t.Fatalf("child recovery: %v\n%s", err, output)
	}
	raw, err := os.ReadFile(filepath.Join(root, "recovered-proof.json"))
	if err != nil {
		t.Fatal(err)
	}
	var proof contracts.InputReconciliation
	if err := json.Unmarshal(raw, &proof); err != nil || proof.Status != "resolved" || proof.ActionID != original.InputID || p.requests.Load() != 1 || p.queries.Load() != 1 {
		t.Fatal(proof, err)
	}
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var retained contracts.NativeInput
	if _, err := db.Get(context.Background(), "input", original.InputID, &retained); err != nil || !reflect.DeepEqual(retained, original) {
		t.Fatal("child recovery rewrote original unknown", retained, err)
	}
	var device contracts.Device
	if _, err := db.Get(context.Background(), "device", h.DeviceID, &device); err != nil || device.Fenced || device.ActiveInputID != "" {
		t.Fatal("child proof did not durably release fence", device, err)
	}
}
