package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

type executionResetProvider struct {
	*testdevice.Provider
	stops, opens atomic.Int32
}

func (p *executionResetProvider) StopSession(ctx context.Context, d contracts.Device) (contracts.NativeSessionStopResult, error) {
	p.stops.Add(1)
	return p.Provider.StopSession(ctx, d)
}
func (p *executionResetProvider) OpenSession(ctx context.Context, d contracts.Device) (contracts.NativeHello, error) {
	p.opens.Add(1)
	return p.Provider.OpenSession(ctx, d)
}
func executionResetFixture(t *testing.T) (*Server, string, *executionResetProvider, contracts.Device) {
	t.Helper()
	s, token := testAPI(t)
	base, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	p := &executionResetProvider{Provider: base}
	s.Authority = authority.New(s.Store, s.Evidence, []providers.Provider{p})
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}}); err != nil {
		t.Fatal(err)
	}
	discovery, err := base.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	d := discovery.Devices[0]
	d.PreparationID = store.ID("prepare")
	prep := contracts.PreparationRecord{PreparationID: d.PreparationID, WorkspaceID: "w", DeviceID: d.DeviceID, Kind: "native", State: "completed", BaseDevice: d, CandidateDevice: d, BindingProof: map[string]any{"sessionId": d.SessionID}}
	if err := s.Store.Batch(ctx, []store.Doc{{Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "preparation", ID: prep.PreparationID, Workspace: "w", Value: prep}}, "test.prepared", d.DeviceID, nil); err != nil {
		t.Fatal(err)
	}
	return s, token, p, d
}
func TestExecutionResetRPCStopsCurrentSessionAndOpensFreshSessionWithoutAppInput(t *testing.T) {
	s, token, p, d := executionResetFixture(t)
	status, response := request(t, s, token, "device.resetExecution", "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("reset")), map[string]any{"deviceId": d.DeviceID})
	if status != 200 || response.Error.Code != "" {
		t.Fatal(status, response.Error)
	}
	raw, _ := json.Marshal(response.Result)
	var actual contracts.Device
	if json.Unmarshal(raw, &actual) != nil {
		t.Fatal(string(raw))
	}
	if actual.SessionID == d.SessionID || actual.SessionID == "" || actual.Fenced || p.stops.Load() != 1 || p.opens.Load() != 1 || len(p.Commands()) != 0 {
		t.Fatal("reset replayed App effects or did not replace its execution session", actual, p.stops.Load(), p.opens.Load(), p.Commands())
	}
}
func TestExecutionResetRPCRejectsAnotherManualOwnerBeforeNativeStop(t *testing.T) {
	s, token, p, d := executionResetFixture(t)
	ctx := context.Background()
	if err := s.Authority.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authority.Acquire(ctx, "w", d.DeviceID, "another-principal", "manual"); err != nil {
		t.Fatal(err)
	}
	status, response := request(t, s, token, "device.resetExecution", "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("reset")), map[string]any{"deviceId": d.DeviceID})
	if status != 200 || response.Error.Code != "FORBIDDEN" || p.stops.Load() != 0 || p.opens.Load() != 0 {
		t.Fatal("foreign principal reset current session", status, response.Error, p.stops.Load(), p.opens.Load())
	}
}
func TestRemovedPerActionReconciliationMethodsHaveNoAliases(t *testing.T) {
	s, token, p, d := executionResetFixture(t)
	for _, method := range []string{"input.reconcile", "device.recoverBoot", "device.planRuntimeRecovery", "device.recoverRuntime"} {
		_, response := request(t, s, token, method, "w", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("removed")), map[string]any{"deviceId": d.DeviceID})
		if response.Error.Code == "" || response.Error.Code == "INVALID_REQUEST_ID" || strings.Contains(response.Error.Message, "private") {
			t.Fatal("removed method remained callable", method, response.Error)
		}
	}
	if p.stops.Load() != 0 || p.opens.Load() != 0 || len(p.Commands()) != 0 {
		t.Fatal("removed method reached provider")
	}
}
