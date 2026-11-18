package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	productcli "dev.vilox/engine/internal/cli"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/errs"
)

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
	fmt.Fprintln(output, err)
}

// Codes identify command usage, authoring, permission and cancellation errors.
// Unclassified Engine/transport failures remain unavailable; messages never
// participate in classification and sealed run verdicts retain their own codes.
var cliExitCodes = map[string]int{
	"INVALID_METHOD_PARAMETERS": 64, "INVALID_JSON": 64, "INVALID_REQUEST": 64, "UNKNOWN_METHOD": 64,
	"REQUEST_TOO_LARGE": 64, "STUDIO_REQUEST_INVALID": 64, "NOT_FOUND": 64,
	"WORKSPACE_REQUIRED": 64, "INVALID_EXPLICIT_ASSET_CLOSURE": 64,
	"AUTHOR_ASSET_NOT_FROZEN": 64, "FROZEN_MOCK_SCOPE_MISSING": 64,
	"DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS": 64,
	"CASE_SOURCE_KIND_INVALID":                      64, "CASE_BASE_INVALID": 64,
	"CASE_BASE_REQUIRES_FLOW": 64, "CASE_DRAFT_REVISION_REQUIRED": 64,
	"CASE_CONTEXT_DECLARATIONS_REQUIRED": 64, "CASE_COLLECTION_REQUIRED": 64,
	"CASE_PLAN_FLOW_INVALID": 64, "CASE_PLAN_CONTEXT_INVALID": 64,
	"CASE_PLAN_MOCK_SCOPE_INVALID": 64, "CASE_PLAN_MOCK_CONFLICT": 64,
	"DEFINITION_MISMATCH": 64, "DEFINITION_ASSET_MISMATCH": 64,
	"DEFINITION_BUNDLE_MISMATCH": 64, "DEFINITION_ENVELOPE_MISMATCH": 64,
	"DEFINITION_IDENTITY_MISMATCH": 64, "DEFINITION_RUNTIME_MISMATCH": 64,
	"DUPLICATE_DEVICE": 64, "FROZEN_CASE_REQUIRED": 64,
	"INVALID_PROJECT_RUN_POLICY": 64, "INVALID_RUN_TEST_SELECTION": 64,
	"INVALID_PROJECT_CONFIG": 64, "PROJECT_NOT_FOUND": 64, "PROJECT_SELECTION_REQUIRED": 64,
	"PROJECT_SELECTION_MISMATCH": 64, "PROJECT_APP_NOT_AUTHORIZED": 64,
	"PROJECT_DEVICE_PLATFORM_MISMATCH": 64, "PROJECT_DEVICE_NOT_SELECTED": 64,
	"FROZEN_PROJECT_SELECTION_NOT_ALLOWED": 64,
	"RUN_TEST_SELECTION_NOT_FOUND":         64, "FLOW_SELECTOR_DECLARATION_INVALID": 64,
	"UNSCOPED_MOCK_RULES_UNSUPPORTED": 64, "INVALID_MOCK_SCOPES": 64,
	"INVALID_MOCK_CONFIG": 64, "INVALID_MOCKSET": 64, "UNSAFE_JSON_INTEGER": 64,
	"INVALID_INSTALL_DECLARATION": 64, "INSTALL_LIFECYCLE_UNSUPPORTED": 64,
	"INSTALL_REQUIRES_TARGET_SET_AND_LIFECYCLE": 64, "INSTALL_TARGETS_REQUIRED": 64,
	"INVALID_INSTALL_TARGET_SET": 64, "INVALID_INSTALL_TARGET": 64,
	"AMBIGUOUS_INSTALL_TARGET": 64, "INSTALL_ASSET_MUST_BE_WORKSPACE_RELATIVE": 64,
	"INSTALL_ASSET_OUTSIDE_FROZEN_SCOPE": 64, "INSTALL_ASSET_BUDGET_OR_TYPE": 64,
	"AUTHOR_COLLECTION_ERROR": 64, "AUTHOR_REGISTRATION_ERROR": 64, "AUTHOR_EXECUTION_ERROR": 64, "FLOW_EXPORT_INVALID": 64,
	"FORBIDDEN": 77, "UNAUTHENTICATED": 77, "HUMAN_REQUIRED": 77,
	"CREDENTIAL_EXPIRED": 77, "CREDENTIAL_REVOKED": 77,
	"MCP_PROJECT_VIEW_DENIED": 77,
	"CANCELLED":               130, "RUN_CANCELLED": 130, "ATTEMPT_CANCELLED": 130,
	"STUDIO_REQUEST_CANCELLED": 130, "NATIVE_EXECUTION_INTERRUPTED": 130,
	"RUN_RESPONSE_INVALID": 70, "DEFINITION_RESPONSE_INVALID": 70, "DEFINITION_PROJECT_SELECTION_MISMATCH": 70, "WORKSPACE_RESPONSE_INVALID": 70, "DEVICE_RESPONSE_INVALID": 70,
}

func cliErrorExit(err error) int {
	var usage *productcli.UsageError
	if errors.As(err, &usage) {
		return 64
	}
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
