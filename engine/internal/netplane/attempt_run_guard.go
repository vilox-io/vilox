package netplane

import (
	"encoding/json"
	"errors"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// A multi-device Run is one shared document whose progress advances from every
// device lane. Network attempt admission must validate ownership and
// cancellation against the current body without treating unrelated cell
// progress as a conflicting edit.
func runAttemptAdmissionGuard(expected contracts.Run, deviceID, sessionID string) store.Doc {
	return store.Doc{Kind: "run", ID: expected.RunID, Workspace: expected.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var current contracts.Run
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if current.RunID != expected.RunID || current.WorkspaceID != expected.WorkspaceID ||
			current.DefinitionHash != expected.DefinitionHash || current.Kind != expected.Kind ||
			current.NetworkSessions[deviceID] != sessionID ||
			!slices.Contains(current.DeviceIDs, deviceID) || current.Lifecycle != "running" ||
			current.SealedAt != "" || current.CancelRequested ||
			slices.Contains(current.CancelledDeviceIDs, deviceID) {
			return errors.New("ATTEMPT_CANCELLED")
		}
		return nil
	}}
}
