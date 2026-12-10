package workersup

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
)

// AuthorError is emitted only by the authored compilation/registration boundary
// or a validated attempt failure. Process and IPC failures retain their own type.
type AuthorError struct {
	Phase                string                    `json:"phase"`
	Code                 string                    `json:"code"`
	Message              string                    `json:"message,omitempty"`
	Stack                string                    `json:"stack,omitempty"`
	CauseCode            string                    `json:"causeCode,omitempty"`
	DiagnosticsTruncated bool                      `json:"diagnosticsTruncated,omitempty"`
	Failures             []contracts.AuthorFailure `json:"failures,omitempty"`
}

func (e *AuthorError) Error() string { return e.Code }
func authorEnvelope(result map[string]any, phase string) (*AuthorError, error) {
	raw, present := result["authorError"]
	if !present {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, errors.New("WORKER_INVALID_RESULT")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var value AuthorError
	if decoder.Decode(&value) != nil || len(value.Failures) != 0 || value.Phase != phase ||
		!((value.Phase == "collect" && value.Code == "AUTHOR_COLLECTION_ERROR") ||
			(value.Phase == "registration" && value.Code == "AUTHOR_REGISTRATION_ERROR")) {
		return nil, errors.New("WORKER_INVALID_RESULT")
	}
	diagnostic := contracts.AuthorFailure{Stage: "body", Index: 0, Code: value.Code, Message: value.Message, Stack: value.Stack, CauseCode: value.CauseCode, DiagnosticsTruncated: value.DiagnosticsTruncated}
	if value.Phase == "registration" {
		diagnostic.Stage = "operation"
	}
	if contracts.Validate("AuthorFailure", diagnostic) != nil {
		return nil, errors.New("WORKER_INVALID_RESULT")
	}
	if value.Phase == "registration" {
		value.Failures = []contracts.AuthorFailure{diagnostic}
	}
	return &value, nil
}
