package hub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"

	"dev.vilox/engine/internal/contracts"
)

// A report binds the complete original Run and holder scope to its sealed
// payload. Matching only the Run ID would also accept a different verdict or
// a missing ownership inventory under that same ID.
func readRunReport(raw []byte, run contracts.Run) (contracts.RunReport, error) {
	report, err := readTyped[contracts.RunReport](raw, "RunReport")
	if err != nil {
		return report, err
	}
	if run.SealedAt == "" || report.WorkspaceID != run.WorkspaceID || report.SealedAt != run.SealedAt || !bytes.Equal(encode(report.Run), encode(run)) || report.NativeScope.RunID != run.RunID || report.NativeScope.WorkspaceID != run.WorkspaceID {
		return report, fail("HUB_ENGINE_RUN_MISMATCH")
	}
	payload, err := base64.StdEncoding.DecodeString(report.SealedPayloadBase64)
	if err != nil || digest(payload) != report.ManifestHash {
		return report, fail("HUB_ARCHIVE_HASH_MISMATCH")
	}
	var sealed struct {
		WorkspaceID string          `json:"workspaceId"`
		Run         json.RawMessage `json:"run"`
		SealedAt    string          `json:"sealedAt"`
		NativeScope json.RawMessage `json:"nativeScope"`
	}
	if err := contracts.DecodeJSON(payload, &sealed); err != nil {
		return report, err
	}
	original, err := readRun(sealed.Run)
	if err != nil {
		return report, err
	}
	scope, err := readTyped[contracts.RunNativeScope](sealed.NativeScope, "RunNativeScope")
	if err != nil {
		return report, err
	}
	if sealed.WorkspaceID != run.WorkspaceID || sealed.SealedAt != run.SealedAt || !bytes.Equal(encode(original), encode(run)) || !bytes.Equal(encode(scope), encode(report.NativeScope)) {
		return report, fail("HUB_ENGINE_RUN_MISMATCH")
	}
	return report, nil
}

func runCriticalCleanupClosed(run contracts.Run) bool {
	for _, resource := range run.Cleanup {
		if resource.Critical && resource.Status != "closed" && (resource.Status != "superseded" || resource.ProofRef == "") {
			return false
		}
	}
	return true
}

// Authority publishes a closed device_hold with a release proof only after
// the original owner's inputs and critical producers permit release. A later
// holder or fence belongs to new admission, not to this immutable Run.
func runDeviceReleaseProven(run contracts.Run, device string, report *contracts.RunReport) bool {
	if !runCriticalCleanupClosed(run) {
		return false
	}
	holds := map[string]bool{}
	for _, resource := range run.Cleanup {
		if resource.Kind != "device_hold" {
			continue
		}
		if resource.OwnerScope != "run" || resource.OwnerID != run.RunID || resource.DeviceID != device || resource.ResourceID == "" || resource.Status != "closed" || resource.ProofRef == "" {
			return false
		}
		holds[resource.ResourceID] = true
	}
	if report == nil {
		return len(holds) > 0
	}
	// Only the schema-validated, sealed inventory can establish that admission
	// never acquired a holder. An absent report/scope/holds field is not empty.
	for _, original := range report.NativeScope.Holds {
		hold, _ := original["holdId"].(string)
		originalDevice, _ := original["deviceId"].(string)
		epoch, _ := original["epoch"].(string)
		if originalDevice != device || epoch == "" || !holds[hold] {
			return false
		}
		delete(holds, hold)
	}
	return len(holds) == 0
}
