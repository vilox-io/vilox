package lifecycle

import (
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestPreparationTerminalFailureRequiresCompleteOwnedClosure(t *testing.T) {
	resource := contracts.ResourceClosure{ResourceID: "prepare:install", OwnerID: "prepare", DeviceID: "device", Kind: "installation", Status: "closed", ProofRef: "bms:9568263"}
	original := contracts.PreparationRecord{PreparationID: "prepare", DeviceID: "device", State: "preparing", Steps: []contracts.PreparationStep{{StepID: "install", State: "dispatching", ResourceIDs: []string{resource.ResourceID}}, {StepID: "launch", State: "planned"}}, Resources: []contracts.ResourceClosure{resource}}
	for _, mode := range []string{"terminal", "unknown", "missing", "pending", "wrong-proof", "wrong-owner", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			before, err := Copy(original)
			if err != nil {
				t.Fatal(err)
			}
			resources := []contracts.ResourceClosure{resource}
			failure := &StepFailure{Code: "INSTALL_FAILED", Proof: resource.ProofRef}
			switch mode {
			case "unknown":
				failure.Proof = ""
				resources[0].Status = "pending"
			case "missing":
				resources = nil
			case "pending":
				resources[0].Status = "pending"
			case "wrong-proof":
				resources[0].ProofRef = "other"
			case "wrong-owner":
				resources[0].OwnerID = "other"
			case "duplicate":
				resources = append(resources, resource)
			}
			next, err := Receipt(original, 0, resources, contracts.Device{}, nil, failure, "finished")
			if !reflect.DeepEqual(before, original) {
				t.Fatal("receipt mutated original plan")
			}
			if mode != "terminal" && mode != "unknown" {
				if err == nil || !reflect.DeepEqual(next, original) {
					t.Fatal("unproven failure accepted", next, err)
				}
				return
			}
			want := "failed"
			if mode == "unknown" {
				want = "unknown"
			}
			if err != nil || next.State != "needs_attention" || next.Steps[0].State != want || next.Steps[1].State != "planned" || next.Steps[0].ErrorCode != failure.Code {
				t.Fatal(next, err)
			}
			if _, err = Begin(next, 1, "later"); err == nil {
				t.Fatal("failed preparation continued")
			}
			if _, err = Complete(next, "later"); err == nil {
				t.Fatal("failed preparation published readiness")
			}
		})
	}
}
