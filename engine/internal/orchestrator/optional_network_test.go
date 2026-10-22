package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"testing"
)

func TestOptionalNetworkDoesNotBlockOtherwiseReadyUIAdmission(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	priv := privacy.New(privacy.NewMemoryKeys())
	ev, err := evidence.New(db, priv)
	if err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	a := authority.New(db, ev, priv, []providers.Provider{p})
	devices, err := a.List(ctx, true)
	if err != nil || len(devices) != 1 {
		t.Fatal(devices, err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	devices, err = a.List(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	n := netplane.New(db, ev, priv)
	t.Cleanup(func() { n.Close() })
	o := &Orchestrator{Authority: a, Net: n}
	for _, testCase := range []struct {
		name, network, scope string
		needsNetwork         bool
	}{
		{name: "UI only"},
		{name: "optional network diagnostic", network: `{"source":"network","required":false}`},
		{name: "network shorthand is required", network: `"network"`, needsNetwork: true},
		{name: "network defaults to required", network: `{"source":"network"}`, needsNetwork: true},
		{name: "explicit required network", network: `{"source":"network","required":true}`, needsNetwork: true},
		{name: "explicit Mock scope", scope: "home", needsNetwork: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			test := workersup.ManifestTest{TestID: "ui", Title: "UI check with optional diagnostics"}
			test.Options.Requires = map[string]json.RawMessage{"visible": json.RawMessage(`"ui"`)}
			if testCase.network != "" {
				test.Options.Requires["wire"] = json.RawMessage(testCase.network)
			}
			test.Options.Network.Scope = testCase.scope
			definition := workersup.Definition{Manifest: []workersup.ManifestTest{test}}
			err := o.validateDeviceAdmission(ctx, definition, []string{devices[0].DeviceID})
			if testCase.needsNetwork {
				if err == nil || err.Error() != "REQUIRED_NETWORK_BINDING_NOT_CONFIGURED" {
					t.Fatal("required network was admitted without a binding", err)
				}
			} else if err != nil {
				t.Fatal("unopened optional network blocked UI task", err)
			}
		})
	}
}
