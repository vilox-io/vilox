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

func TestExecutorReplacementCannotSupersedeUnclosedResources(t *testing.T) {
	for _, state := range []string{"preparing", "completed", "interrupted", "closing", "needs_attention"} {
		d := contracts.Device{DeviceID: "device", Fenced: true, HoldID: "hold", PreparationID: "prior", SessionID: "session"}
		r := contracts.PreparationRecord{PreparationID: "new", DeviceID: d.DeviceID, BaseDevice: d, Kind: "executor", KeepFenced: true}
		prior := contracts.PreparationRecord{PreparationID: "prior", DeviceID: d.DeviceID, State: state}
		if _, _, err := Claim(r, d, &prior); err == nil {
			t.Fatalf("executor replacement superseded %s resources", state)
		}
	}
}

func TestNativePreparationClaimsOnlyAnUnownedDeviceOrClosedBinding(t *testing.T) {
	device := contracts.Device{DeviceID: "device", Fenced: true}
	plan := contracts.PreparationRecord{PreparationID: "new", DeviceID: device.DeviceID, BaseDevice: device, Kind: "native"}
	_, claimed, err := Claim(plan, device, nil)
	if err != nil || claimed.PreparationID != plan.PreparationID || !claimed.Fenced {
		t.Fatal("explicit preparation could not claim an unprepared device", claimed, err)
	}
	for _, field := range []string{"hold", "input", "session", "preparation"} {
		changed := device
		var previous *contracts.PreparationRecord
		switch field {
		case "hold":
			changed.HoldID = "owner"
		case "input":
			changed.ActiveInputID = "unknown"
		case "session":
			changed.SessionID = "unclosed"
		case "preparation":
			changed.PreparationID = "old"
			previous = &contracts.PreparationRecord{PreparationID: "old", DeviceID: device.DeviceID, State: "needs_attention"}
		}
		if _, _, err = Claim(plan, changed, previous); err == nil {
			t.Fatal("preparation superseded a retained native owner", field)
		}
	}
}
func TestExecutorClaimRequiresSameSessionAndClosedPriorSource(t *testing.T) {
	d := contracts.Device{DeviceID: "device", Fenced: true, HoldID: "hold", PreparationID: "prior", SessionID: "session"}
	prior := contracts.PreparationRecord{PreparationID: "prior", DeviceID: d.DeviceID, State: "resources_closed"}
	r := contracts.PreparationRecord{PreparationID: "new", DeviceID: d.DeviceID, BaseDevice: d, Kind: "executor", KeepFenced: true}
	if _, _, err := Claim(r, d, &prior); err != nil {
		t.Fatal(err)
	}
	for _, resource := range []contracts.ResourceClosure{
		{ResourceID: "prior:runner", Critical: true, Status: "unresolved"},
		{ResourceID: "prior:runner", Critical: true, Status: "closed"},
		{ResourceID: "prior:runner", RequiredForVerdict: true, Status: "pending"},
	} {
		contradictory := prior
		contradictory.Resources = []contracts.ResourceClosure{resource}
		if _, _, err := Claim(r, d, &contradictory); err == nil {
			t.Fatal("state string concealed an unclosed source", resource)
		}
	}
	for _, kind := range []string{"active-input", "different-session", "missing-session", "unfenced", "foreign-owner", "fence-policy"} {
		changed, plan, previous := d, r, prior
		switch kind {
		case "active-input":
			changed.ActiveInputID = "active"
		case "different-session":
			changed.SessionID = "other"
		case "missing-session":
			plan.BaseDevice.SessionID = ""
		case "unfenced":
			changed.Fenced = false
		case "foreign-owner":
			previous.DeviceID = "other"
		case "fence-policy":
			plan.KeepFenced = false
		}
		if _, _, err := Claim(plan, changed, &previous); err == nil {
			t.Fatal("invalid replacement accepted", kind)
		}
	}
}
