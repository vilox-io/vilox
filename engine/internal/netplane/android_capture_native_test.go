package netplane

import (
	"context"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

func TestAndroidCaptureResultStoresActualApps(t *testing.T) {
	uid := int64(10123)
	result := contracts.NativeNetworkCaptureResult{
		PlanHash:   "plan_hash",
		ActualApps: []contracts.NativeNetworkCaptureApp{{AppID: "com.example.app", Uid: &uid}},
	}
	var record androidCaptureRecord

	applyAndroidCaptureResult(&record, result)

	if record.Plan.PlanHash != result.PlanHash || len(record.Plan.ActualApps) != 1 {
		t.Fatalf("captured plan = %#v", record.Plan)
	}
	app := record.Plan.ActualApps[0]
	if app.AppID != "com.example.app" || app.Uid == nil || *app.Uid != uid {
		t.Fatalf("captured apps = %#v", record.Plan.ActualApps)
	}
	result.ActualApps[0].AppID = "changed"
	if record.Plan.ActualApps[0].AppID != "com.example.app" {
		t.Fatal("captured apps alias the native result")
	}
}

func TestAndroidCaptureWaitStatusPollsTransitionalState(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	service := &AndroidCaptureService{n: New(db, nil)}
	record := androidCaptureTestRecord("starting")
	record.LastRequestID = "request_test"
	record.Pending = true
	if err := db.Put(ctx, "android_capture", record.Capture.CaptureID, record.Capture.WorkspaceID, record); err != nil {
		t.Fatal(err)
	}
	reader := &androidStatusTestReader{results: []contracts.NativeNetworkCaptureResult{
		androidCaptureTestResult(record, "starting"),
		androidCaptureTestResult(record, "active"),
	}}
	ctx = context.WithValue(ctx, androidCaptureReaderKey{}, reader)

	capture, err := service.observeStatus(ctx, record.Capture.WorkspaceID, record.Capture.CaptureID, record.LastRequestID, true)
	if err != nil {
		t.Fatal(err)
	}
	if capture.State != "running" || reader.calls != 2 {
		t.Fatalf("capture state = %q after %d status reads", capture.State, reader.calls)
	}
	for i, request := range reader.requests {
		if !request.WaitForSettlement {
			t.Fatalf("status request %d did not wait: %#v", i, request)
		}
	}
}

func TestAndroidCaptureAttemptRunningUsesLiveCaptureState(t *testing.T) {
	capture := contracts.AndroidNetworkCapture{
		State:      "running",
		EventAfter: "not-a-cursor",
		EventHigh:  "not-a-cursor",
		NativeResult: contracts.NativeNetworkCaptureResult{
			State:           "active",
			AppScopeApplied: true,
		},
	}
	if err := attemptRunning(capture); err != nil {
		t.Fatalf("active capture was not running: %v", err)
	}

	capture.NativeResult.AppScopeApplied = false
	if err := attemptRunning(capture); err == nil {
		t.Fatal("capture without applied app scope was reported running")
	}
}

func TestAndroidCaptureClosedResultReleasesDeviceOwner(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	service := &AndroidCaptureService{n: New(db, nil)}
	record := androidCaptureTestRecord("running")
	owner := androidCaptureOwner{DeviceID: record.Device.DeviceID, CaptureID: record.Capture.CaptureID, WorkspaceID: record.Capture.WorkspaceID}
	closure := captureResource(record)
	if err := db.Put(ctx, "android_capture", record.Capture.CaptureID, record.Capture.WorkspaceID, record); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "android_capture_owner", owner.DeviceID, "", owner); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "closure", closure.ResourceID, record.Capture.WorkspaceID, closure); err != nil {
		t.Fatal(err)
	}

	result := androidCaptureTestResult(record, "closed")
	capture, err := service.receive(ctx, record, 0, result, nil)
	if err != nil {
		t.Fatal(err)
	}
	if capture.State != "closed" {
		t.Fatalf("capture state = %q", capture.State)
	}
	var storedOwner androidCaptureOwner
	if _, err := db.Get(ctx, "android_capture_owner", owner.DeviceID, &storedOwner); err != nil {
		t.Fatal(err)
	}
	if storedOwner.CaptureID != "" || storedOwner.WorkspaceID != "" {
		t.Fatalf("device owner still references closed capture: %#v", storedOwner)
	}
	var storedClosure contracts.ResourceClosure
	if _, err := db.GetInWorkspace(ctx, "closure", closure.ResourceID, record.Capture.WorkspaceID, &storedClosure); err != nil {
		t.Fatal(err)
	}
	if storedClosure.Status != "closed" || storedClosure.ProofRef != capture.ProofRef {
		t.Fatalf("closure = %#v, capture proof = %q", storedClosure, capture.ProofRef)
	}
}

func TestAndroidCaptureAdmissionReleasesClosedDeviceOwner(t *testing.T) {
	ctx := context.Background()
	db := netplaneTestStore(t)
	n := New(db, nil)
	n.AndroidCapture = &AndroidCaptureService{n: n}
	record := androidCaptureTestRecord("closed")
	owner := androidCaptureOwner{DeviceID: record.Device.DeviceID, CaptureID: record.Capture.CaptureID, WorkspaceID: record.Capture.WorkspaceID}
	if err := db.Put(ctx, "android_capture", record.Capture.CaptureID, record.Capture.WorkspaceID, record); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "android_capture_owner", owner.DeviceID, "", owner); err != nil {
		t.Fatal(err)
	}
	session := Session{SessionID: "session_next", WorkspaceID: record.Capture.WorkspaceID, DeviceID: record.Device.DeviceID}

	guards, err := n.androidCaptureAdmissionLocked(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	var ownerGuard store.Doc
	for _, guard := range guards {
		if guard.Kind == "android_capture_owner" {
			ownerGuard = guard
			break
		}
	}
	replacement, ok := ownerGuard.Value.(androidCaptureOwner)
	if ownerGuard.ReadOnly || !ok || replacement.DeviceID != session.DeviceID || replacement.CaptureID != "" || ownerGuard.Expected == nil {
		t.Fatalf("owner guard = %#v", ownerGuard)
	}
	if err := db.Batch(ctx, guards, "network.android_capture_admission", session.SessionID, nil); err != nil {
		t.Fatal(err)
	}
	var storedOwner androidCaptureOwner
	if _, err := db.Get(ctx, "android_capture_owner", owner.DeviceID, &storedOwner); err != nil {
		t.Fatal(err)
	}
	if storedOwner.CaptureID != "" || storedOwner.WorkspaceID != "" {
		t.Fatalf("closed capture still owns device: %#v", storedOwner)
	}
}

type androidStatusTestReader struct {
	results  []contracts.NativeNetworkCaptureResult
	requests []contracts.NativeNetworkCaptureStatusRequest
	calls    int
}

func (r *androidStatusTestReader) NetworkCaptureStatus(_ context.Context, _ contracts.Device, _ providers.NetworkCapturePlan, request contracts.NativeNetworkCaptureStatusRequest) (contracts.NativeNetworkCaptureResult, error) {
	r.requests = append(r.requests, request)
	if r.calls >= len(r.results) {
		return contracts.NativeNetworkCaptureResult{}, errors.New("unexpected status call")
	}
	result := r.results[r.calls]
	r.calls++
	return result, nil
}

func (r *androidStatusTestReader) NetworkCaptureEvents(context.Context, contracts.Device, contracts.NativeNetworkCaptureEventsRequest) (contracts.NativeNetworkCaptureEventsResult, error) {
	return contracts.NativeNetworkCaptureEventsResult{}, errors.New("unexpected event call")
}

func androidCaptureTestRecord(state string) androidCaptureRecord {
	now := store.Now()
	owner := contracts.NativeNetworkCaptureOwner{
		DeviceID:         "device_test",
		PreparationID:    "preparation_test",
		NetworkSessionID: "session_test",
		RouteID:          "route_test",
		CaptureID:        "capture_test",
		Generation:       "generation_test",
	}
	capture := contracts.AndroidNetworkCapture{
		CaptureID:        owner.CaptureID,
		WorkspaceID:      "workspace_test",
		PrincipalID:      "principal_test",
		EngineInstance:   "engine_test",
		SessionID:        owner.NetworkSessionID,
		BindingID:        "binding_test",
		ResourceID:       owner.CaptureID + ":vpn",
		State:            state,
		Owner:            owner,
		AppIDs:           []string{"com.example.app"},
		PrepareRequestID: "prepare_request_test",
		EventAfter:       "0",
		EventHigh:        "0",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	return androidCaptureRecord{
		Capture:   capture,
		Ownership: androidCaptureOwnership{Kind: "manual", BindingID: capture.BindingID, RouteID: owner.RouteID},
		Device:    contracts.Device{DeviceID: owner.DeviceID},
		Route: contracts.ProxyRoute{
			RouteID:      owner.RouteID,
			WorkspaceID:  capture.WorkspaceID,
			SessionID:    capture.SessionID,
			DeviceID:     owner.DeviceID,
			ProxyAddress: "127.0.0.1:8080",
		},
		Plan: providers.NetworkCapturePlan{
			Platform:     "android",
			Owner:        owner,
			AppIDs:       capture.AppIDs,
			ProxyAddress: "127.0.0.1:8080",
		},
	}
}

func androidCaptureTestResult(record androidCaptureRecord, state string) contracts.NativeNetworkCaptureResult {
	uid := int64(10123)
	return contracts.NativeNetworkCaptureResult{
		ProtocolVersion:    contracts.NativeProtocolVersion,
		DeviceID:           record.Capture.Owner.DeviceID,
		PreparationID:      record.Capture.Owner.PreparationID,
		NetworkSessionID:   record.Capture.Owner.NetworkSessionID,
		RouteID:            record.Capture.Owner.RouteID,
		CaptureID:          record.Capture.Owner.CaptureID,
		Generation:         record.Capture.Owner.Generation,
		State:              state,
		ActualApps:         []contracts.NativeNetworkCaptureApp{{AppID: record.Capture.AppIDs[0], Uid: &uid}},
		TunClosed:          state == "closed",
		ProducersRetired:   state == "closed",
		EventHighWatermark: "0",
		Platform:           "android",
		AppScopeApplied:    true,
		Permission:         "granted",
	}
}
