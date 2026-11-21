package orchestrator

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
)

// Report fixtures do not need a Worker, but their attempt capture still belongs
// to a real prepared Authority device and the same native lifecycle adapter.
func attachManagedNetworkDevice(t *testing.T, o *Orchestrator, deviceID string) {
	t.Helper()
	provider, err := testdevice.NewDevice(t.TempDir(), deviceID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { provider.Close() })
	o.Authority = authority.New(o.Store, o.Evidence, []providers.Provider{provider})
	o.Auth = authz.New(o.Store)
	if _, err := o.Authority.List(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if err := o.Authority.ProbeControls(t.Context()); err != nil {
		t.Fatal(err)
	}
	prepareManagedNetworkCapture(t, o, deviceID)
}

func prepareManagedNetworkCapture(t *testing.T, o *Orchestrator, deviceID string) {
	t.Helper()
	if _, err := o.Authority.Prepare(t.Context(), deviceID, providers.Preparation{WorkspaceID: "w"}); err != nil {
		t.Fatal("prepare managed native carrier", err)
	}
	configureManagedNetworkCaptureForDevice(t, o, deviceID)
}

// Preparation itself uses Authority and the isolated provider. Its physical
// identity fields and the VPN boundary are fixture facts, not device evidence.
func configureManagedNetworkCapture(t *testing.T, o *Orchestrator) {
	t.Helper()
	configureManagedNetworkCaptureForDevice(t, o, "fake-device")
}

func configureManagedNetworkCaptureForDevice(t *testing.T, o *Orchestrator, deviceID string) {
	t.Helper()
	ctx := context.Background()
	var device contracts.Device
	dr, err := o.Store.Get(ctx, "device", deviceID, &device)
	if err != nil {
		t.Fatal(err)
	}
	var preparation contracts.PreparationRecord
	pr, err := o.Store.GetInWorkspace(ctx, "preparation", device.PreparationID, "w", &preparation)
	if err != nil || preparation.State != "completed" || preparation.CandidateDevice.DeviceID != device.DeviceID {
		t.Fatal("managed capture lacks its completed native preparation", preparation, err)
	}
	device.DebugTarget, device.BootIdentity, device.ConnectionGeneration = "fixture", "managed-boot", "managed-connection"
	preparation.CandidateDevice = device
	if err := o.Store.Batch(ctx, []store.Doc{{Kind: "device", ID: device.DeviceID, Value: device, Expected: &dr}, {Kind: "preparation", ID: device.PreparationID, Workspace: "w", Value: preparation, Expected: &pr}}, "test.managed_capture_identity", device.DeviceID, nil); err != nil {
		t.Fatal(err)
	}
	if err := o.Net.ConfigureAndroidCapture(netplane.AndroidCaptureConfig{Adapter: newLifecycleCaptureNative(), EngineInstance: "fixture"}); err != nil {
		t.Fatal(err)
	}
}

func registerManagedNetworkAttempt(t *testing.T, o *Orchestrator, run contracts.Run, hold contracts.Hold, id string) contracts.Attempt {
	t.Helper()
	cell := runCellForTest(t, run, hold.DeviceID)
	a := contracts.Attempt{CellID: cell.CellID, AssignmentRevision: cell.AssignmentRevision, AttemptID: id, RunID: run.RunID, DefinitionHash: run.DefinitionHash, DeviceID: hold.DeviceID, HoldID: hold.HoldID, EpochAtStart: hold.Epoch, SessionIDAtStart: hold.SessionID, Lifecycle: "running", StartedAt: store.Now()}
	if err := o.registerAttempt(context.Background(), run, a); err != nil {
		t.Fatal(err)
	}
	return a
}

func storedManagedNetworkCapture(t *testing.T, o *Orchestrator, attempt string) contracts.AndroidNetworkCapture {
	t.Helper()
	var index struct {
		CaptureID string `json:"captureId"`
	}
	if _, err := o.Store.GetInWorkspace(t.Context(), "android_attempt_capture", attempt, "w", &index); err != nil {
		t.Fatal(err)
	}
	var record struct {
		Capture contracts.AndroidNetworkCapture `json:"capture"`
	}
	if _, err := o.Store.GetInWorkspace(t.Context(), "android_capture", index.CaptureID, "w", &record); err != nil {
		t.Fatal(err)
	}
	return record.Capture
}

func assertManagedNetworkCaptureClosed(t *testing.T, o *Orchestrator, attempt contracts.Attempt) {
	t.Helper()
	ctx := t.Context()
	capture := storedManagedNetworkCapture(t, o, attempt.AttemptID)
	var binding contracts.Binding
	if _, err := o.Store.GetInWorkspace(ctx, "binding", attempt.BindingID, "w", &binding); err != nil || binding.OwnerID != attempt.RunID || binding.AttemptID != attempt.AttemptID || binding.DeviceID != attempt.DeviceID || capture.BindingID != binding.BindingID || capture.Owner.NetworkSessionID != binding.SessionID || capture.Owner.DeviceID != attempt.DeviceID {
		t.Fatal("capture did not retain the registered attempt binding", capture, binding, err)
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err := o.Store.GetInWorkspace(ctx, "network_endpoint", binding.EndpointID, "w", &endpoint); err != nil || endpoint.RouteID != capture.Owner.RouteID || endpoint.ClientGeneration != attempt.HoldID {
		t.Fatal("capture lost its exact route/client owner", capture, endpoint, err)
	}
	var preparation contracts.PreparationRecord
	if _, err := o.Store.GetInWorkspace(ctx, "preparation", capture.Owner.PreparationID, "w", &preparation); err != nil || preparation.State != "completed" || len(preparation.Steps) == 0 || preparation.CandidateDevice.DeviceID != attempt.DeviceID || preparation.CandidateDevice.PreparationID != capture.Owner.PreparationID {
		t.Fatal("capture bypassed actual Authority preparation", preparation, err)
	}
	var closure contracts.ResourceClosure
	if _, err := o.Store.GetInWorkspace(ctx, "closure", capture.ResourceID, "w", &closure); err != nil || closure.Status != "closed" || closure.ProofRef == "" || capture.ProofRef != closure.ProofRef || capture.State != "closed" || capture.EventAfter != "2" || capture.EventAfter != capture.EventHigh || capture.PrepareRequestID == "" || capture.StopIntent.RequestID == "" || capture.StopIntent.RequestID != capture.NativeResult.Operation.RequestID || capture.NativeResult.Operation.Kind != "stop" || !capture.NativeResult.TunClosed || !capture.NativeResult.ProducersRetired {
		t.Fatal("capture closure lacks original Stop and complete native journal", capture, closure, err)
	}
	for sequence, state := range map[string]string{"1": "active", "2": "closed"} {
		var event contracts.NativeNetworkCaptureEvent
		want := `{"kind":"capture_state","facts":{"state":"` + state + `"}}`
		if _, err := o.Store.GetInWorkspace(ctx, "android_capture_event", capture.CaptureID+":"+sequence, "w", &event); err != nil || event.Sequence != sequence || event.EventJson != want || event.Sha256 != digest.Hash([]byte(want)) {
			t.Fatal("capture cursor lacks its actual native producer event", event, err)
		}
	}
	t.Logf("native capture producer closed: run=%s attempt=%s binding=%s device=%s preparation=%s capture=%s prepare=%s stop=%s route=%s journal=%s/%s", attempt.RunID, attempt.AttemptID, binding.BindingID, attempt.DeviceID, capture.Owner.PreparationID, capture.CaptureID, capture.PrepareRequestID, capture.StopIntent.RequestID, capture.Owner.RouteID, capture.EventAfter, capture.EventHigh)
}

func logManagedPreparationFailure(t *testing.T, o *Orchestrator, attempt contracts.Attempt) {
	t.Helper()
	for _, id := range attempt.EvidenceRefs {
		raw, item, release, err := o.Authority.Evidence.ReadOwned(context.Background(), id, "w")
		if err != nil {
			t.Log("read original preparation evidence", id, err)
			continue
		}
		if item.Kind == "attempt_preparation" {
			t.Logf("original preparation failure: %s", raw)
		}
		release()
	}
}

func logManagedRunPreparationFailures(t *testing.T, o *Orchestrator, runID string) {
	t.Helper()
	var run contracts.Run
	if _, err := o.Store.GetInWorkspace(context.Background(), "run", runID, "w", &run); err != nil {
		t.Log("read original run preparation", err)
		return
	}
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, err := o.Store.GetInWorkspace(context.Background(), "attempt", id, "w", &attempt); err != nil {
			t.Log("read original attempt preparation", err)
			continue
		}
		logManagedPreparationFailure(t, o, attempt)
	}
}

func TestManagedNetworkFixtureUsesPublicCaptureAndCompleteOriginalJournal(t *testing.T) {
	o, run, hold, session, _ := managedNetworkFixture(t, nil)
	var operations contracts.ResourceClosure
	if !contains(run.AttemptIDs, "attempt") {
		t.Fatal("fixture bypassed atomic parent run registration", run)
	}
	if _, err := o.Store.GetInWorkspace(t.Context(), "closure", "attempt:operations", "w", &operations); err != nil || operations.Kind != "attempt_operations" || operations.Status != "closed" || operations.ProofRef == "" {
		t.Fatal("fixture discarded its managed operation obligation", operations, err)
	}
	device, err := o.Authority.Device(t.Context(), hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	var preparation contracts.PreparationRecord
	if _, err := o.Store.GetInWorkspace(t.Context(), "preparation", device.PreparationID, "w", &preparation); err != nil || preparation.State != "completed" || len(preparation.Steps) == 0 || preparation.CandidateDevice.DebugTarget != device.DebugTarget {
		t.Fatal("fixture bypassed Authority preparation", preparation, err)
	}
	capture := storedManagedNetworkCapture(t, o, "attempt")
	if capture.State != "closed" || capture.ProofRef == "" || capture.EventAfter != "2" || capture.EventAfter != capture.EventHigh || capture.StopIntent.RequestID != capture.NativeResult.Operation.RequestID || capture.NativeResult.Operation.Kind != "stop" || capture.Owner.PreparationID != device.PreparationID || len(capture.AppIDs) != 1 || capture.AppIDs[0] != "dev.vilox.fixture" {
		t.Fatal("initial public activation/closure bypassed native journal proof", capture)
	}
	for _, sequence := range []string{"1", "2"} {
		var event contracts.NativeNetworkCaptureEvent
		if _, err := o.Store.GetInWorkspace(t.Context(), "android_capture_event", capture.CaptureID+":"+sequence, "w", &event); err != nil || event.Sequence != sequence || event.EventJson == "" {
			t.Fatal("native journal cursor outran its actual event", event, err)
		}
	}
	attempt := registerManagedNetworkAttempt(t, o, run, hold, "next-managed")
	binding, err := o.Net.ActivateRun(t.Context(), "w", hold.DeviceID, run.RunID, session.SessionID, attempt.AttemptID, contracts.NetworkEndpointClient{AppID: "dev.vilox.fixture", DefinitionHash: run.DefinitionHash, ClientGeneration: hold.HoldID}, "", nil, contracts.NetworkEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	attempt.BindingID = binding.BindingID
	if err := o.Store.Put(t.Context(), "attempt", attempt.AttemptID, "w", attempt); err != nil {
		t.Fatal(err)
	}
	running := storedManagedNetworkCapture(t, o, attempt.AttemptID)
	if running.CaptureID == capture.CaptureID || running.State != "running" || running.NativeResult.State != "active" || running.BindingID != binding.BindingID || running.EventAfter != "1" || running.EventAfter != running.EventHigh {
		t.Fatal("next public attempt did not acquire its own real capture state", running)
	}
	if _, err := o.Net.CloseRun(t.Context(), "w", session.SessionID, hold.DeviceID, run.RunID); err != nil {
		t.Fatal(err)
	}
	if err := o.retireAttemptOperations(t.Context(), "w", attempt); err != nil {
		t.Fatal(err)
	}
	closed := storedManagedNetworkCapture(t, o, attempt.AttemptID)
	if closed.State != "closed" || closed.ProofRef == "" || closed.EventAfter != "2" {
		t.Fatal("public CloseRun bypassed native Stop/journal", closed)
	}
}
