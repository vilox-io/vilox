package lifecycle

import (
	"dev.vilox/engine/internal/contracts"
	"testing"
)

func TestCancellationCannotBeUndoneByLateStart(t *testing.T) {
	r := contracts.Run{RunID: "r", DefinitionHash: "d", DeviceIDs: []string{"A", "B"}, Lifecycle: "queued"}
	r, err := ApplyRun(r, RunEvent{Kind: "cancel"})
	if err != nil {
		t.Fatal(err)
	}
	r, err = ApplyRun(r, RunEvent{Kind: "start"})
	if err != nil || !r.CancelRequested || r.Lifecycle != "stopping" {
		t.Fatal(r, err)
	}
	if _, err = ApplyRun(r, RunEvent{Kind: "register_attempt", DeviceID: "A", Attempt: contracts.Attempt{AttemptID: "a", RunID: "r", DeviceID: "A", DefinitionHash: "d"}}); err == nil {
		t.Fatal("cancelled run admitted attempt")
	}
}
func TestPerDeviceCancellationKeepsOtherDeviceAdmissible(t *testing.T) {
	r := contracts.Run{RunID: "r", DefinitionHash: "d", DeviceIDs: []string{"A", "B"}, Lifecycle: "running"}
	r, err := ApplyRun(r, RunEvent{Kind: "cancel_device", DeviceID: "A"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"A", "B"} {
		next, err := ApplyRun(r, RunEvent{Kind: "register_attempt", DeviceID: id, Attempt: contracts.Attempt{AttemptID: "attempt-" + id, RunID: "r", DeviceID: id, DefinitionHash: "d"}})
		if id == "A" && err == nil {
			t.Fatal("cancelled A admitted")
		}
		if id == "B" && (err != nil || len(next.AttemptIDs) != 1) {
			t.Fatal("A cancellation blocked B", next, err)
		}
	}
}

func TestBootRecoveryCannotSupersedeAnUnclosedReplacement(t *testing.T) {
	for _, state := range []string{"preparing", "completed", "interrupted", "closing", "needs_attention"} {
		d := contracts.Device{DeviceID: "device", Fenced: true, HoldID: "hold", PreparationID: "prior"}
		r := contracts.PreparationRecord{PreparationID: "new", DeviceID: d.DeviceID, Kind: "boot", KeepFenced: true, Parameters: map[string]any{"oldProducerClosure": "preparation-resources-closed:prior"}}
		prior := contracts.PreparationRecord{PreparationID: "prior", DeviceID: d.DeviceID, State: state}
		if _, _, err := Claim(r, d, &prior, nil); err == nil {
			t.Fatalf("boot recovered over %s", state)
		}
	}
}

func TestHoldFreeBootClaimRequiresValidatedPreparationBoundary(t *testing.T) {
	d := contracts.Device{DeviceID: "device", Fenced: true, PreparationID: "prior"}
	prior := contracts.PreparationRecord{PreparationID: "prior", DeviceID: d.DeviceID, State: "resources_closed"}
	r := contracts.PreparationRecord{PreparationID: "new", DeviceID: d.DeviceID, Kind: "boot", KeepFenced: true, Parameters: map[string]any{"oldProducerClosure": "preparation-resources-closed:prior", "runtimeRecoveryIntentId": "intent", "runtimeRecoveryRoundId": "round", "runtimeRecoveryBoundaryProofId": "boundary"}}
	if _, _, err := Claim(r, d, &prior, nil); err == nil {
		t.Fatal("untrusted parameters admitted hold-free boot")
	}
	auth := &BootRecoveryAuthorization{IntentID: "intent", RoundID: "round", PreparationID: "prior", BoundaryProofID: "boundary"}
	if _, _, err := Claim(r, d, &prior, auth); err != nil {
		t.Fatal(err)
	}
	for _, which := range []string{"input", "round", "boundary"} {
		changed := d
		bad := *auth
		switch which {
		case "input":
			changed.ActiveInputID = "active"
		case "round":
			bad.RoundID = "foreign"
		case "boundary":
			bad.BoundaryProofID = "foreign"
		}
		if _, _, err := Claim(r, changed, &prior, &bad); err == nil {
			t.Fatal("invalid boundary admitted", which)
		}
	}
}
