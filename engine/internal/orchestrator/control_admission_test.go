package orchestrator

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/workersup"
)

type admissionControl struct {
	providers.Provider
	probed []string
}

func (p *admissionControl) ProbeControl(ctx context.Context, d contracts.Device) error {
	p.probed = append(p.probed, d.DeviceID)
	return p.Provider.ProbeControl(ctx, d)
}

func TestIdleDeviceAdmissionConfirmsOnlyApplicableSelection(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	native, err := testdevice.NewMulti(t.TempDir(), 3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(native.Close)
	p := &admissionControl{Provider: native}
	a := authority.New(db, ev, []providers.Provider{p})
	devices, err := a.List(ctx, true)
	if err != nil || len(devices) != 3 {
		t.Fatal(devices, err)
	}
	for _, d := range devices {
		d.Control = contracts.DeviceControl{Status: "ready", ProviderInstance: d.ProviderInstance, JournalInstanceID: d.JournalInstanceID, ControllerBinding: d.ControllerBinding, CheckedAt: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)}
		if err = db.Put(ctx, "device", d.DeviceID, "", d); err != nil {
			t.Fatal(err)
		}
	}
	n := netplane.New(db, ev)
	t.Cleanup(func() { n.Close() })
	o := &Orchestrator{Authority: a, Net: n}
	test := workersup.ManifestTest{TestID: "ui", Title: "idle UI task"}
	test.Options.Requires = map[string]json.RawMessage{"visible": json.RawMessage(`"ui"`)}
	definition := workersup.Definition{Manifest: []workersup.ManifestTest{test}}
	for i := 0; i < 2; i++ {
		if err := o.validateDeviceAdmission(ctx, definition, []string{devices[0].DeviceID}, nil); err != nil {
			t.Fatal("idle device requires a manual warmup before submission", err)
		}
	}
	if len(p.probed) != 1 || p.probed[0] != devices[0].DeviceID {
		t.Fatal("admission probed unrelated/fresh devices", p.probed)
	}
	for _, kind := range []string{"hold", "input", "run"} {
		rows, err := db.List(ctx, kind, "")
		if err != nil || len(rows) != 0 {
			t.Fatal("admission itself created execution state", kind, rows, err)
		}
	}
	for _, d := range devices[1:] {
		current, err := a.Device(ctx, d.DeviceID)
		if err != nil || authority.RequireControl(current) == nil {
			t.Fatal("admission refreshed an unrelated idle device", current, err)
		}
	}
}
