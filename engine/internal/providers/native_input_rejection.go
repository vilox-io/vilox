package providers

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"fmt"
	"net/http"
)

// NativeInputRejectedError is a request refusal, not a device journal receipt.
// Only the pinned native endpoint can prove that validation rejected this new
// input ID before admission. A generic HTTP failure proves no such boundary.
type NativeInputRejectedError struct {
	Rejection contracts.NativeInputRejection
}

func (e *NativeInputRejectedError) Error() string { return "NATIVE_INPUT_NOT_ADMITTED" }

func (e *NativeInputRejectedError) Matches(command contracts.NativeCommand) bool {
	r := e.Rejection
	return r.Code == "NATIVE_INPUT_NOT_ADMITTED" && r.Method == "input" &&
		r.InputID != "" && r.InputID == command.InputID &&
		r.PayloadHash != "" && r.PayloadHash == command.PayloadHash &&
		r.ControllerBinding != "" && r.ControllerBinding == command.ControllerBinding &&
		r.Epoch != "" && r.Epoch == command.Epoch &&
		r.ProviderInstance != "" && r.ProviderInstance == command.ProviderInstance &&
		r.JournalInstanceID != "" && r.JournalInstanceID == command.JournalInstanceID &&
		r.Operation != "" && r.Operation == command.Operation
}

func decodeInputRejection(status int, body []byte, request any) error {
	fallback := fmt.Errorf("native input: status %d", status)
	command, ok := request.(contracts.NativeCommand)
	if status != http.StatusBadRequest || len(body) > 4096 || !ok {
		return fallback
	}
	var rejection contracts.NativeInputRejection
	if json.Unmarshal(body, &rejection) != nil {
		return fallback
	}
	// Validate the received object too: typed decoding alone would discard
	// unknown fields such as an unrecognized dispatch claim.
	var wire any
	if json.Unmarshal(body, &wire) != nil || contracts.Validate("NativeInputRejection", wire) != nil {
		return fallback
	}
	failure := &NativeInputRejectedError{Rejection: rejection}
	if !failure.Matches(command) {
		return fallback
	}
	return failure
}
