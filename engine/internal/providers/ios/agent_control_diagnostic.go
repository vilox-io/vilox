package ios

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dev.vilox/engine/internal/providers"
)

// This wrapper preserves the original cause. Only fixed stages, numeric
// statuses and platform error domains leave the read boundary as diagnostics.
type agentControlReadError struct {
	stage    string
	readKind string
	cause    error
}

func (e *agentControlReadError) Error() string { return e.cause.Error() }
func (e *agentControlReadError) Unwrap() error { return e.cause }

func agentControlReadFailure(stage string, cause error) error {
	var pending *providers.IOSAgentControlResponsePending
	var existing *agentControlReadError
	if cause == nil || errors.As(cause, &pending) {
		return cause
	}
	if errors.As(cause, &existing) {
		if stage == "output_response" || stage == "original_operation" || stage == "original_owner" || stage == "response_identity" {
			existing.readKind = stage
		}
		return cause
	}
	return &agentControlReadError{stage: stage, cause: cause}
}

func (e *agentControlReadError) IOSAgentControlReadDiagnostic() map[string]any {
	d := map[string]any{"stage": e.stage, "causeCodes": providers.FailureCodes(e.cause)}
	if e.readKind != "" {
		d["readKind"] = e.readKind
	}
	if errors.Is(e.cause, context.DeadlineExceeded) {
		d["contextCode"] = "deadline_exceeded"
	} else if errors.Is(e.cause, context.Canceled) {
		d["contextCode"] = "cancelled"
	}
	var command *providers.CommandError
	if errors.As(e.cause, &command) {
		if errors.Is(command.ContextErr, context.DeadlineExceeded) {
			d["contextCode"] = "deadline_exceeded"
		} else if errors.Is(command.ContextErr, context.Canceled) {
			d["contextCode"] = "cancelled"
		}
		d["exitCode"] = command.ExitCode
		d["outputComplete"] = command.OutputComplete
		d["signaled"] = command.Signal != nil
		// Inspect structured error envelopes only, never response/result values.
		codes := agentControlPlatformCodes(command.Stdout)
		if len(codes) == 0 {
			codes = agentControlPlatformCodes(command.Stderr)
		}
		d["platformErrors"] = codes
	}
	return d
}

type agentControlPlatformCode struct {
	Domain string `json:"domain"`
	Code   int64  `json:"code"`
}

func agentControlPlatformCodes(raw []byte) []agentControlPlatformCode {
	result := []agentControlPlatformCode{}
	if len(raw) > 64<<10 {
		return result
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil {
		return result
	}
	var walk func(json.RawMessage, int)
	walk = func(raw json.RawMessage, depth int) {
		if depth > 8 || len(result) >= 8 {
			return
		}
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) != nil {
			return
		}
		var domain string
		var code int64
		if json.Unmarshal(object["domain"], &domain) == nil && json.Unmarshal(object["code"], &code) == nil && len(domain) <= 128 &&
			(domain == "NSPOSIXErrorDomain" || domain == "NSCocoaErrorDomain" || strings.HasPrefix(domain, "com.apple.")) {
			valid := true
			for _, c := range domain {
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
					valid = false
					break
				}
			}
			if valid {
				result = append(result, agentControlPlatformCode{domain, code})
			}
		}
		for _, key := range []string{"error", "underlyingError", "NSUnderlyingError", "userInfo"} {
			if child := object[key]; len(child) != 0 {
				walk(child, depth+1)
			}
		}
	}
	if root := envelope["error"]; len(root) != 0 {
		walk(root, 0)
	}
	return result
}
