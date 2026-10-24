package providers

import (
	"bytes"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
)

type observationFailureCode string

const (
	observationRequestInvalid   observationFailureCode = "NATIVE_OBSERVATION_REQUEST_INVALID"
	observationTransportFailed  observationFailureCode = "NATIVE_OBSERVATION_TRANSPORT_FAILED"
	observationResponseInvalid  observationFailureCode = "NATIVE_OBSERVATION_RESPONSE_INVALID"
	observationDecodeFailed     observationFailureCode = "NATIVE_OBSERVATION_DECODE_FAILED"
	observationValidationFailed observationFailureCode = "NATIVE_OBSERVATION_VALIDATION_FAILED"
	observationBindingFailed    observationFailureCode = "NATIVE_OBSERVATION_BINDING_FAILED"
)

// NativeReadFailure exposes only a canonical fixed code. The original transport
// or validation error remains available for internal errors.Is/As, never as its
// public message or a field in the native response.
type NativeReadFailure struct {
	code  observationFailureCode
	cause error
}

func (e *NativeReadFailure) Error() string {
	if e != nil && validObservationFailureCode(string(e.code)) {
		return string(e.code)
	}
	return string(observationResponseInvalid)
}

func (e *NativeReadFailure) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// NativeReadFailureCode is the preparation receipt's sole trusted read-error
// extractor. An arbitrary error with the same text is not a typed native proof.
func NativeReadFailureCode(err error) string {
	var failure *NativeReadFailure
	if errors.As(err, &failure) && failure != nil && validObservationFailureCode(string(failure.code)) {
		return string(failure.code)
	}
	return ""
}

func validObservationFailureCode(code string) bool {
	return contracts.Validate("NativeReadError", map[string]any{"method": "observe", "code": code}) == nil
}

func observationFailure(code observationFailureCode, cause error) error {
	return &NativeReadFailure{code: code, cause: cause}
}

// ObservationCaptureChanged invalidates a read when a platform adapter proves
// that its capture bookends changed. It never authorizes replaying an input.
func ObservationCaptureChanged(cause error) error {
	return observationFailure("NATIVE_OBSERVATION_CAPTURE_CHANGED", cause)
}

// A native read error is a small, exact object. Reject duplicate keys, unknown
// keys, non-string values and trailing JSON before trusting its canonical code.
func decodeObservationFailure(response *http.Response, body []byte) error {
	return decodeReadFailure(response, body, "observe")
}

func decodeReadFailure(response *http.Response, body []byte, method string) error {
	invalid := func() error {
		return observationFailure(observationResponseInvalid, errors.New("invalid native read failure response"))
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return invalid()
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return invalid()
	}
	fields := map[string]any{}
	for decoder.More() {
		token, err = decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] != nil || key != "method" && key != "code" {
			return invalid()
		}
		var value string
		if err = decoder.Decode(&value); err != nil {
			return invalid()
		}
		fields[key] = value
	}
	if token, err = decoder.Token(); err != nil || token != json.Delim('}') {
		return invalid()
	}
	if _, err = decoder.Token(); err != io.EOF || fields["method"] != method || contracts.Validate("NativeReadError", fields) != nil {
		return invalid()
	}
	code := fields["code"].(string)
	status := http.StatusInternalServerError
	switch code {
	case "NATIVE_OBSERVATION_BUSY", "NATIVE_OBSERVATION_SESSION_CHANGED", "NATIVE_OBSERVATION_SESSION_STOPPING", "NATIVE_OBSERVATION_CAPTURE_CHANGED":
		status = http.StatusConflict
	case "NATIVE_OBSERVATION_REQUEST_INVALID":
		status = http.StatusBadRequest
	}
	if response.StatusCode != status {
		return invalid()
	}
	return observationFailure(observationFailureCode(code), nil)
}
