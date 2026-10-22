package authority

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// Authored model requests have a stable identity before capture and inference.
// PayloadHash still binds the final observation and native command. Both
// identities live on the same NativeInput, including an uncertain dispatch.
func (a *Authority) InputRequestHash(workspace string, request map[string]any) (string, error) {
	if len(request) == 0 {
		return "", errors.New("AUTHORED_INPUT_REQUEST_REQUIRED")
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	key, err := a.Privacy.WorkspaceKey(workspace)
	if err != nil {
		return "", err
	}
	digest := hmac.New(sha256.New, key)
	digest.Write([]byte("vilox-authored-input-v1\x00"))
	digest.Write(encoded)
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func sameInputRequest(input contracts.NativeInput, hold contracts.Hold, attempt, payloadHash, requestHash string) bool {
	if input.OwnerID != hold.OwnerID || input.DeviceID != hold.DeviceID || input.AttemptID != attempt {
		return false
	}
	if requestHash != "" {
		return input.AuthoredRequestHash == requestHash
	}
	return input.AuthoredRequestHash == "" && input.PayloadHash == payloadHash
}

// PriorInputForRequest is a query, even after cancellation or fencing. A caller
// must use it before asking a model to ground a repeated authored input.
func (a *Authority) PriorInputForRequest(ctx context.Context, workspace, hold, attempt, id string, request map[string]any) (contracts.NativeInput, bool, error) {
	if id == "" {
		return contracts.NativeInput{}, false, errors.New("INPUT_ID_REQUIRED")
	}
	h, err := a.Hold(ctx, hold, workspace)
	if err != nil {
		return contracts.NativeInput{}, false, err
	}
	hash, err := a.InputRequestHash(workspace, request)
	if err != nil {
		return contracts.NativeInput{}, false, err
	}
	lane := a.lane(h.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	var input contracts.NativeInput
	_, err = a.Store.GetInWorkspace(ctx, "input", id, workspace, &input)
	if errors.Is(err, store.ErrNotFound) {
		return input, false, nil
	}
	if err != nil {
		return input, false, err
	}
	if !sameInputRequest(input, h, attempt, "", hash) {
		return input, true, errors.New("INPUT_ID_CONFLICT")
	}
	if pending(input) {
		return input, true, &Error{Code: "INPUT_UNCERTAIN", InputID: id, Settlement: input.Settlement}
	}
	return input, true, nil
}

func (a *Authority) InputForRequest(ctx context.Context, workspace, hold, attempt, id, operation string, params map[string]any, observationID string, request map[string]any) (contracts.NativeInput, error) {
	hash, err := a.InputRequestHash(workspace, request)
	if err != nil {
		return contracts.NativeInput{}, err
	}
	return a.input(ctx, workspace, hold, attempt, id, operation, params, observationID, hash)
}
