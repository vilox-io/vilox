package ios

import (
	"context"
	"debug/macho"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// A protocol failure happens after the owned launcher was admitted, but before
// a native session exists. No successful hello or historical process proof is
// invented to let the ordinary preparation finalizer close it.
func failedRunnerConnect(t *testing.T, p *Provider, r contracts.PreparationRecord) contracts.PreparationRecord {
	t.Helper()
	for index := range r.Steps {
		var err error
		r, err = lifecycle.Begin(r, index, store.Now())
		if err != nil {
			t.Fatal(err)
		}
		if r.Steps[index].Kind == "native_connect" {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			result, connectErr := p.ExecutePreparation(ctx, r, index)
			cancel()
			if connectErr == nil {
				t.Fatal("the controlled connection unexpectedly succeeded")
			}
			r, err = lifecycle.Receipt(r, index, result.Resources, result.Device, result.Binding,
				&lifecycle.StepFailure{Code: "NATIVE_CONNECT_FAILED"}, store.Now())
			if err != nil {
				t.Fatal(err)
			}
			return r
		}
		r, err = lifecycle.Receipt(r, index, providers.FinishedResources(r, index, "owned-test-launch-step", true), contracts.Device{}, nil, nil, store.Now())
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("missing native connection step")
	return r
}

func closeFailedRunner(t *testing.T, p *Provider, record contracts.PreparationRecord) contracts.PreparationRecord {
	t.Helper()
	if record.State != "needs_attention" || record.CandidateDevice.SessionID != "" || providers.BindingString(record, "sessionId") != "" {
		t.Fatal("failure fixture manufactured a native session", record)
	}
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := record.BaseDevice
	d.PreparationID, d.Fenced = record.PreparationID, true
	if err := db.Batch(context.Background(), []store.Doc{
		{Kind: "preparation", ID: record.PreparationID, Workspace: record.WorkspaceID, Value: record},
		{Kind: "device", ID: d.DeviceID, Value: d},
	}, "test.failed_start", record.PreparationID, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(providers.PreparationDir(p.Registry, record), 0700); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(context.Background(), "workspace", record.WorkspaceID, record.WorkspaceID, contracts.Workspace{WorkspaceID: record.WorkspaceID, Evidence: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	a := authority.New(db, ev, []providers.Provider{p})
	closed, err := a.ClosePreparationResources(context.Background(), record.WorkspaceID, record.PreparationID)
	if err != nil || closed.State != "resources_closed" {
		t.Fatal("hello failure stranded an owned Runner", closed, err)
	}
	for _, resource := range closed.Resources {
		if resource.Status != "closed" || resource.ProofRef == "" {
			t.Fatal("owned source not actually closed", resource)
		}
	}
	if closed.CandidateDevice.SessionID != "" {
		t.Fatal("cleanup fabricated a session", closed.CandidateDevice)
	}
	return closed
}

func TestFailedPhysicalRunnerConnectionClosesOwnedSourceWithoutHello(t *testing.T) {
	f := physicalProcessTestFixture(t)
	// This endpoint is deliberately not the fixture's official CoreDevice route.
	// The Runner already exists; connection admission fails before hello.
	f.r.BindingProof["endpoint"] = "http://127.0.0.1:1"
	r := failedRunnerConnect(t, f.p, f.r)
	f.allowTermination(t, 77)
	f.write(t, "processes-after-terminate", map[string]any{"info": map[string]any{"outcome": "success"}, "result": map[string]any{
		"deviceIdentifier": physicalCoreID, "runningProcesses": []physicalProcess{{PID: 1, Executable: "file:///sbin/launchd"}},
	}})
	closeFailedRunner(t, f.p, r)
	assertPhysicalTermination(t, f, 77, 1)
}

func TestFailedSimulatorHelloClosesOwnedSourceAndDoesNotRetryBadProtocol(t *testing.T) {
	p, record, prep, root := prepFixture(t)
	r, err := p.PlanPreparation(context.Background(), record, prep)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v2/hello" {
			t.Error("unexpected native request", request.URL.Path)
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"protocolVersion": "invalid"})
	}))
	defer server.Close()
	r.BindingProof["endpoint"] = server.URL
	bundle := filepath.Join(root, "Devices", simulatorID, "data", "Containers", "Bundle", "Application", "owned-start", runnerAppName)
	executable := writeBundle(t, bundle, runnerBundleID, "iPhoneSimulator", 7, macho.CpuArm64)
	if err := os.WriteFile(filepath.Join(root, "container.txt"), []byte(bundle+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "processes.txt"), []byte("PID Status Label\n77 0 UIKitApplication:"+runnerBundleID+"[owned]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p.processTool = filepath.Join(root, "owned-ps")
	if err := os.WriteFile(p.processTool, []byte("#!/bin/sh\nprintf '%s\\n' '77 "+executable+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	r = failedRunnerConnect(t, p, r)
	if calls.Load() != 1 {
		t.Fatal("a definite protocol error was retried as startup delay", calls.Load())
	}
	closeFailedRunner(t, p, r)
	commands, err := os.ReadFile(filepath.Join(root, "commands"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(commands), "simctl terminate "+simulatorID+" "+runnerBundleID+"\n") != 1 {
		t.Fatal("cleanup did not close only the selected Runner", string(commands))
	}
}

func TestPhysicalLaunchRefusesAnExistingSourceWithoutClaimingItsResources(t *testing.T) {
	f := physicalProcessTestFixture(t)
	for index, step := range f.r.Steps {
		if step.Kind != "launch" {
			continue
		}
		result, err := f.p.ExecutePreparation(context.Background(), f.r, index)
		if err == nil {
			t.Fatal("launch overwrote the existing source")
		}
		for _, resource := range result.Resources {
			if resource.Status != "closed" || resource.ProofRef != "not-dispatched" {
				t.Fatal("foreign source was claimed", resource)
			}
		}
		assertPhysicalInspectionOnly(t, f)
		return
	}
	t.Fatal("missing launch")
}
