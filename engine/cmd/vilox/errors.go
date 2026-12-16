package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/errs"
)

func cliErrorMessage(err error) string {
	code := errs.CodeOf(err)
	switch code {
	case "RUNTIME_SIGNING_IDENTITY_CHANGED":
		return "RUNTIME_SIGNING_IDENTITY_CHANGED: the existing Vilox runtime is signed by a different macOS identity and was not replaced. If this is an older development build, back up and move the runtime directory aside, then rerun the installer. macOS privacy permissions are tied to the code identity and must be approved again."
	case "RUNTIME_DIRECTORY_UNSAFE":
		if detail := errs.Detail(err); detail != "" {
			return "RUNTIME_DIRECTORY_UNSAFE: " + detail + ". Fix the owner and run chmod 700 on the directory, then retry."
		}
		return "RUNTIME_DIRECTORY_UNSAFE: the runtime directory must be a real directory owned by the current user with mode 0700. Fix its owner and permissions with chmod 700, then retry."
	}
	return err.Error()
}

type callErrorView struct {
	*client.CallError
	Message string              `json:"message"`
	Related []*client.CallError `json:"relatedErrors,omitempty"`
}

// Cleanup can fail after an earlier RPC (for example an archive read). Retain
// every original request locator instead of discarding a joined mutation error.
func structuredCallError(err error) *callErrorView {
	var calls []*client.CallError
	var visit func(error)
	visit = func(current error) {
		if current == nil {
			return
		}
		if call, ok := current.(*client.CallError); ok {
			calls = append(calls, call)
			return
		}
		if joined, ok := current.(interface{ Unwrap() []error }); ok {
			for _, cause := range joined.Unwrap() {
				visit(cause)
			}
		} else if wrapped, ok := current.(interface{ Unwrap() error }); ok {
			visit(wrapped.Unwrap())
		}
	}
	visit(err)
	if len(calls) == 0 {
		return nil
	}
	return &callErrorView{CallError: calls[0], Message: err.Error(), Related: calls[1:]}
}

func writeCLIError(output io.Writer, err error) {
	if details := structuredCallError(err); details != nil {
		_ = json.NewEncoder(output).Encode(details)
		return
	}
	code := errs.CodeOf(err)
	if code == "" {
		code = "OPERATION_FAILED"
	}
	_ = json.NewEncoder(output).Encode(map[string]any{"error": map[string]any{"code": code, "message": cliErrorMessage(err)}})
}

// Codes identify command usage, authoring, permission and cancellation errors.
// Unclassified Engine/transport failures remain unavailable; messages never
// participate in classification and sealed run verdicts retain their own codes.
var cliExitCodes = map[string]int{
	"INVALID_METHOD_PARAMETERS": 64, "INVALID_JSON": 64, "INVALID_REQUEST": 64, "UNKNOWN_METHOD": 64, "METHOD_NOT_RPC": 64,
	"REQUEST_TOO_LARGE": 64, "STUDIO_REQUEST_INVALID": 64, "NOT_FOUND": 64,
	"WORKSPACE_REQUIRED": 64, "MOCK_SCOPE_MISSING": 64,
	"APPLICATION_REQUIRED": 64, "APPLICATION_NOT_FOUND": 64, "APPLICATION_AMBIGUOUS": 64, "APPLICATION_WORKSPACE_MISMATCH": 64,
	"CASE_NOT_FOUND":             64,
	"DEFINITION_MISMATCH":        64,
	"INVALID_PROJECT_RUN_POLICY": 64,
	"INVALID_PROJECT_CONFIG":     64, "PROJECT_NOT_FOUND": 64,
	"PROJECT_SELECTION_MISMATCH": 64, "PROJECT_APP_NOT_AUTHORIZED": 64,
	"UNSCOPED_MOCK_RULES_UNSUPPORTED": 64, "INVALID_MOCK_SCOPES": 64,
	"INVALID_MOCK_CONFIG": 64, "INVALID_MOCKSET": 64, "UNSAFE_JSON_INTEGER": 64,
	"AUTHOR_COLLECTION_ERROR": 64, "AUTHOR_REGISTRATION_ERROR": 64, "AUTHOR_EXECUTION_ERROR": 64,
	"FORBIDDEN": 77, "HUMAN_REQUIRED": 77,
	"CANCELLED": 130, "STUDIO_REQUEST_CANCELLED": 130, "NATIVE_EXECUTION_INTERRUPTED": 130,
	"RUN_RESPONSE_INVALID": 70,
	"ENGINE_BUSY":          75, "ENGINE_CLOSING": 75, "ENGINE_STOPPED": 69,
	"RUNTIME_IN_USE": 75, "RUNTIME_NOT_INSTALLED": 69,
}

func cliErrorExit(err error) int {
	if errors.Is(err, context.Canceled) {
		return 130
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return 124
	}
	code := ""
	var call *client.CallError
	if errors.As(err, &call) {
		code = call.APIError.Code
	} else {
		code = errs.CodeOf(err)
	}
	if exit, ok := cliExitCodes[code]; ok {
		return exit
	}
	return 69
}
