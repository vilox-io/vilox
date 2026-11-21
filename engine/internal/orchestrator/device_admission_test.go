package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	testworker "dev.vilox/engine/internal/testsupport/worker"
	"dev.vilox/engine/internal/workersup"
)

type independentControlProvider struct {
	providers.Provider
	blocked          atomic.Bool
	entered, release chan struct{}
}

func (p *independentControlProvider) ProbeControl(ctx context.Context, d contracts.Device) error {
	if d.DeviceID == "fake-device" && p.blocked.CompareAndSwap(true, false) {
		close(p.entered)
		select {
		case <-p.release:
			return errors.New("CONTROL_CARRIER_UNAVAILABLE")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return p.Provider.ProbeControl(ctx, d)
}

// Real author processes call Orchestrator over HTTP and dispatch through the
// production Authority. Only the platform SDK is an isolated two-device fixture.
func independentRunFixture(t *testing.T, withNetwork bool) (*Orchestrator, *testdevice.Multi, *independentControlProvider, string) {
	t.Helper()
	var devices *testdevice.Multi
	var control *independentControlProvider
	o, _, _, _, _ := shutdownProviderFixture(t, func(first *testdevice.Provider) providers.Provider {
		second, err := testdevice.NewDevice(t.TempDir(), "second-device")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { second.Close() })
		devices = &testdevice.Multi{Devices: map[string]*testdevice.Provider{"fake-device": first, "second-device": second}}
		control = &independentControlProvider{Provider: devices, entered: make(chan struct{}), release: make(chan struct{})}
		return control
	})
	script := `import fs from 'node:fs';const s=JSON.parse(fs.readFileSync(process.argv[3],'utf8'));const t=s.manifest.find(t=>t.testId===process.argv[4]);const id=process.env.VILOX_ATTEMPT_ID;
const call=async(operation,params)=>{const r=await fetch(process.env.VILOX_SOCKET,{method:'POST',headers:{authorization:'Bearer '+process.env.VILOX_ATTEMPT_TOKEN,'content-type':'application/json'},body:JSON.stringify({attemptId:id,operation,params})});const v=await r.json();if(!r.ok)throw Error(v.error.code);return v};
await call('launch',{inputId:id+':launch'});await call('check.ui',{obligationId:'visible',matcher:'text',selector:{id:'login'},expected:'登录'});
emitResult({testId:t.testId,hash:t.hash,status:'completed',error:'',fenced:false});`
	o.Workers.Bootstrap = testworker.Write(t, "export const independentLanes=true;\n", script)
	first := workersup.ManifestTest{TestID: "first", Title: "first independent case", Hash: "first"}
	first.Options.Requires = map[string]json.RawMessage{"visible": json.RawMessage(`"ui"`)}
	first.Options.TimeoutMs = 5000
	next := first
	next.TestID, next.Title, next.Hash = "next", "next native case", "next"
	if withNetwork {
		first.Options.Requires = map[string]json.RawMessage{"visible": json.RawMessage(`"ui"`), "wire": json.RawMessage(`"network"`)}
		first.Options.Network.Scope = "capture"
	}
	config := map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}}, "mockScopes": map[string]any{"capture": []any{}}}
	snapshot := workersup.Snapshot{SourceGraph: map[string]string{}, Version: "1.0.0", ProtocolVersion: contracts.ProtocolVersion,
		BundleHash: workersup.Hash(nil), Manifest: []workersup.ManifestTest{first, next}, Config: config}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	valueHash, hashErr := workersup.SnapshotHash(raw)
	if hashErr != nil {
		t.Fatal(hashErr)
	}
	snapshot.Hash = valueHash
	raw, err = json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err = os.WriteFile(path, raw, 0400); err != nil {
		t.Fatal(err)
	}
	definition := workersup.Definition{WorkspaceID: "w", SnapshotPath: path, SnapshotHash: workersup.Hash(raw), Manifest: snapshot.Manifest, Config: config}
	definition.DefinitionHash = workersup.DefinitionIdentity("w", definition.SnapshotHash, nil)
	if err = o.Store.Batch(context.Background(), []store.Doc{
		{Kind: "definition", ID: definition.DefinitionHash, Workspace: "w", Value: definition},
		{Kind: "case_version", ID: "independent:1", Workspace: "w", Value: contracts.CaseVersion{WorkspaceID: "w", CaseID: "independent", Version: 1, DefinitionHash: definition.DefinitionHash}},
	}, "fixture", "independent", nil); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		principal, err := o.Auth.Authenticate(request.Context(), request.Header.Get("Authorization"))
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var call struct {
			AttemptID, Operation string
			Params               map[string]any
		}
		if json.NewDecoder(request.Body).Decode(&call) != nil {
			http.Error(w, "invalid call", http.StatusBadRequest)
			return
		}
		result, err := o.Op(request.Context(), principal, "w", call.AttemptID, call.Operation, call.Params)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": err.Error()}})
			return
		}
		json.NewEncoder(w).Encode(result)
	}))
	t.Cleanup(server.Close)
	o.Workers.Socket = server.URL
	return o, devices, control, definition.DefinitionHash
}

func independentRunState(t *testing.T, o *Orchestrator, run contracts.Run, ready func(contracts.Run, []contracts.Attempt) bool) (contracts.Run, []contracts.Attempt) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		current, err := o.Status(context.Background(), "w", run.RunID)
		if err != nil {
			t.Fatal(err)
		}
		attempts := []contracts.Attempt{}
		for _, id := range current.AttemptIDs {
			var attempt contracts.Attempt
			if _, err = o.Store.Get(context.Background(), "attempt", id, &attempt); err != nil {
				t.Fatal(err)
			}
			attempts = append(attempts, attempt)
		}
		if ready(current, attempts) {
			return current, attempts
		}
		select {
		case <-deadline:
			t.Fatalf("independent execution did not progress: %+v %+v", current, attempts)
		case <-tick.C:
		}
	}
}

func TestBusyDeviceDoesNotRollBackAnotherDevicesExecution(t *testing.T) {
	o, devices, _, definition := independentRunFixture(t, false)
	ctx := context.Background()
	other, err := o.Authority.Acquire(ctx, "w", "fake-device", "other-operator", "manual")
	if err != nil {
		t.Fatal(err)
	}
	run, err := o.Start(ctx, "w", definition, []string{"fake-device", "second-device"}, "regression", StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	run, attempts := independentRunState(t, o, run, func(r contracts.Run, _ []contracts.Attempt) bool { return r.SealedAt != "" })
	if len(attempts) != 2 || len(run.DeviceFailures) != 1 || run.DeviceFailures[0].DeviceID != "fake-device" || run.DeviceFailures[0].Code != "DEVICE_BUSY" {
		t.Fatal(run, attempts)
	}
	for _, a := range attempts {
		if a.DeviceID != "second-device" || a.Verdict.Headline != "pass" {
			t.Fatal("unrelated device did not complete", a)
		}
	}
	if len(devices.Devices["fake-device"].Commands()) != 0 || len(devices.Devices["second-device"].Commands()) != 2 {
		t.Fatal("wrong device was driven")
	}
	retained, err := o.Authority.Hold(ctx, other.HoldID, "w")
	if err != nil || retained.State != "active" {
		t.Fatal("another owner was released", retained, err)
	}
	plan, err := o.runPlan(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	for _, cell := range caseResults(run, plan, attempts) {
		if cell.DeviceID == "fake-device" && (cell.PreparationFailure == nil || cell.Verdict.Headline != "incomplete") {
			t.Fatal("blocked device lost its preparation reason", cell)
		}
	}
}

func TestSlowControlPreparationDoesNotSerializeIndependentDevices(t *testing.T) {
	o, devices, control, definition := independentRunFixture(t, false)
	ctx := context.Background()
	d, err := o.Authority.Device(ctx, "fake-device")
	if err != nil {
		t.Fatal(err)
	}
	d.Control.CheckedAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	if err = o.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	control.blocked.Store(true)
	defer func() {
		select {
		case <-control.release:
		default:
			close(control.release)
		}
	}()
	run, err := o.Start(ctx, "w", definition, []string{"fake-device", "second-device"}, "regression", StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	completionSignal(t, control.entered)
	independentRunState(t, o, run, func(_ contracts.Run, attempts []contracts.Attempt) bool {
		finished := 0
		for _, a := range attempts {
			if a.DeviceID == "second-device" && a.SealedAt != "" && a.Verdict.Headline == "pass" {
				finished++
			}
		}
		return finished == 2
	})
	if len(devices.Devices["fake-device"].Commands()) != 0 {
		t.Fatal("unprepared device received input")
	}
	close(control.release)
	run, _ = independentRunState(t, o, run, func(r contracts.Run, _ []contracts.Attempt) bool { return r.SealedAt != "" })
	if len(run.DeviceFailures) != 1 || run.DeviceFailures[0].Stage != "control" || run.DeviceFailures[0].Code != "DEVICE_CONTROL_UNAVAILABLE" ||
		!slices.Contains(run.DeviceFailures[0].Causes, "CONTROL_CARRIER_UNAVAILABLE") {
		t.Fatal(run)
	}
}

func TestNetworkPreparationFailureLeavesNativeCasesRunnable(t *testing.T) {
	for _, borrowedElsewhere := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing-selection", true: "other-borrower"}[borrowedElsewhere], func(t *testing.T) {
			o, devices, _, definition := independentRunFixture(t, true)
			ctx := context.Background()
			selection := map[string]string{}
			var session contracts.NetworkSession
			if borrowedElsewhere {
				var err error
				session, err = o.Net.Open(ctx, netplane.Session{WorkspaceID: "w", DeviceID: "fake-device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
				if err != nil {
					t.Fatal(err)
				}
				if _, err = o.Net.Borrow(ctx, "w", session.SessionID, "fake-device", "other-run"); err != nil {
					t.Fatal(err)
				}
				selection["fake-device"] = session.SessionID
			}
			run, err := o.Start(ctx, "w", definition, []string{"fake-device"}, "regression", StartOptions{NetworkSessions: selection})
			if err != nil {
				t.Fatal(err)
			}
			_, attempts := independentRunState(t, o, run, func(r contracts.Run, _ []contracts.Attempt) bool { return r.SealedAt != "" })
			if len(attempts) != 2 || attempts[0].Lifecycle != "prepare_failed" || len(attempts[0].Inputs) != 0 || len(attempts[0].EvidenceRefs) == 0 || attempts[1].TestID != "next" || attempts[1].Verdict.Headline != "pass" {
				t.Fatal(attempts)
			}
			if len(devices.Devices["fake-device"].Commands()) != 1 {
				t.Fatal("network failure dispatched an author or blocked the native successor")
			}
			if borrowedElsewhere {
				var retained contracts.NetworkSession
				if _, err = o.Store.Get(ctx, "network_session", session.SessionID, &retained); err != nil || retained.Owner.Kind != "run" || retained.Owner.RunID != "other-run" {
					t.Fatal("another borrower was changed", retained, err)
				}
			}
		})
	}
}

func TestExplorationPreparationRetainsCauseWithoutRunningTheGoal(t *testing.T) {
	for _, stage := range []string{"device.admission", "network.admission"} {
		t.Run(stage, func(t *testing.T) {
			o, devices, _, _ := independentRunFixture(t, false)
			ctx := context.Background()
			preparation, err := o.PrepareExploration(ctx, "w", []string{"fake-device"}, contracts.ExplorationSpec{Goal: "Check the current page", DecisionSource: "host"})
			if err != nil {
				t.Fatal(err)
			}
			selection := map[string]string{}
			expected := "DEVICE_BUSY"
			if stage == "device.admission" {
				if _, err := o.Authority.Acquire(ctx, "w", "fake-device", "other-operator", "manual"); err != nil {
					t.Fatal(err)
				}
			} else {
				session, err := o.Net.Open(ctx, netplane.Session{WorkspaceID: "w", DeviceID: "fake-device", Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "managed-principal"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
				if err != nil {
					t.Fatal(err)
				}
				if _, err = o.Net.Borrow(ctx, "w", session.SessionID, "fake-device", "other-run"); err != nil {
					t.Fatal(err)
				}
				selection["fake-device"] = session.SessionID
				expected = "MANUAL_NETWORK_BUSY"
			}
			run, err := o.Explore(ctx, "w", preparation.DefinitionHash, selection)
			if err != nil {
				t.Fatal(err)
			}
			_, attempts := independentRunState(t, o, run, func(r contracts.Run, _ []contracts.Attempt) bool { return r.SealedAt != "" })
			if len(attempts) != 1 || attempts[0].Lifecycle != "prepare_failed" || len(attempts[0].EvidenceRefs) != 1 || len(attempts[0].Inputs) != 0 || attempts[0].GeneratedDraft.CaseID != "" {
				t.Fatal(attempts)
			}
			body, _, release, err := o.Evidence.ReadOwned(ctx, attempts[0].EvidenceRefs[0], "w")
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			var diagnostic struct {
				Stage, Error string
				Causes       []string
			}
			if json.Unmarshal(body, &diagnostic) != nil || diagnostic.Stage != stage || diagnostic.Error != expected || !slices.Contains(diagnostic.Causes, expected) {
				t.Fatal(string(body))
			}
			if len(devices.Devices["fake-device"].Commands()) != 0 {
				t.Fatal("failed preparation dispatched native input")
			}
		})
	}
}
