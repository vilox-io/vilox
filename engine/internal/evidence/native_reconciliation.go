package evidence

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// SealNativeReconciliationSupplement binds the new snapshot independently of
// the original run. The exact bytes are carried for lossless offline hashing.
func SealNativeReconciliationSupplement(s *contracts.NativeReconciliationSupplement) error {
	payload, err := nativeSupplementPayload(*s)
	if err != nil {
		return err
	}
	s.SupplementHash = contentHash(payload)
	s.SupplementPayloadBase64 = base64.StdEncoding.EncodeToString(payload)
	return contracts.Validate("NativeReconciliationSupplement", *s)
}

func nativeSupplementPayload(s contracts.NativeReconciliationSupplement) ([]byte, error) {
	raw, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err = contracts.DecodeJSON(raw, &fields); err != nil {
		return nil, err
	}
	delete(fields, "supplementHash")
	delete(fields, "supplementPayloadBase64")
	return json.Marshal(fields)
}

// The ZIP carries the supplement as its own object as well as in report.json.
// No arbitrary note field can contribute late evidence or replace the seal.
func nativeReconciliationArchive(body []byte, workspace, runID string) ([]byte, error) {
	var envelope struct {
		ManifestHash        string                                    `json:"manifestHash"`
		SealedPayloadBase64 string                                    `json:"sealedPayloadBase64"`
		Supplement          *contracts.NativeReconciliationSupplement `json:"nativeReconciliationSupplement"`
	}
	if err := contracts.DecodeJSON(body, &envelope); err != nil {
		return nil, err
	}
	if envelope.Supplement == nil {
		return nil, nil
	}
	s := *envelope.Supplement
	if err := contracts.Validate("NativeReconciliationSupplement", s); err != nil {
		return nil, err
	}
	payload, err := base64.StdEncoding.DecodeString(s.SupplementPayloadBase64)
	if err != nil || contentHash(payload) != s.SupplementHash {
		return nil, errors.New("NATIVE_RECONCILIATION_HASH_MISMATCH")
	}
	expected, err := nativeSupplementPayload(s)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(payload, expected) {
		return nil, errors.New("NATIVE_RECONCILIATION_PAYLOAD_MISMATCH")
	}
	original, err := base64.StdEncoding.DecodeString(envelope.SealedPayloadBase64)
	if err != nil || contentHash(original) != envelope.ManifestHash || s.OriginalManifestHash != envelope.ManifestHash || s.WorkspaceID != workspace || s.RunID != runID {
		return nil, errors.New("NATIVE_RECONCILIATION_REPORT_MISMATCH")
	}
	var sealed struct {
		WorkspaceID string                  `json:"workspaceId"`
		Run         contracts.Run           `json:"run"`
		Inputs      []contracts.NativeInput `json:"nativeInputs"`
	}
	if err = contracts.DecodeJSON(original, &sealed); err != nil {
		return nil, err
	}
	if sealed.WorkspaceID != workspace || sealed.Run.RunID != runID || sealed.Run.WorkspaceID != workspace || sealed.Run.SealedAt == "" {
		return nil, errors.New("NATIVE_RECONCILIATION_REPORT_MISMATCH")
	}
	originals := map[string]contracts.NativeInput{}
	for _, input := range sealed.Inputs {
		originals[input.InputID] = input
	}
	seen := map[string]bool{}
	for _, entry := range s.Inputs {
		input, exists := originals[entry.InputID]
		proof := entry.Proof
		if !exists || seen[entry.InputID] || input.OwnerID != runID || input.Operation != "act" || input.CertaintyMode != "native_rpc" || input.StudioState != "dispatching" || (input.Settlement != "interrupted" && input.Settlement != "running") || input.HoldID != entry.HoldID || input.DeviceID != entry.DeviceID || input.SessionID != entry.SessionID || input.PayloadHash != entry.PayloadHash || input.InputID != entry.ActionID || proof.InputID != input.InputID || proof.DeviceID != input.DeviceID || proof.SessionID != input.SessionID || proof.ActionID != input.InputID {
			return nil, errors.New("NATIVE_RECONCILIATION_ORIGINAL_MISMATCH")
		}
		seen[entry.InputID] = true
	}
	return json.Marshal(s)
}
