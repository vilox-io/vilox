package ios

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dev.vilox/engine/internal/providers"
)

// Preserve the original cause with structured statuses and, for an owner read
// failure, the separately bounded directory metadata. Never retain contents.
type agentControlReadError struct {
	stage     string
	readKind  string
	cause     error
	directory map[string]any
}

func (e *agentControlReadError) Error() string { return e.cause.Error() }
func (e *agentControlReadError) Unwrap() error { return e.cause }

// CoreDevice reports a not-yet-readable mailbox node without an underlying
// POSIX error. Keep observing only the original operation within its deadline.
func agentControlOriginalNodePending(err error, name string) bool {
	var command *providers.CommandError
	if !errors.As(err, &command) || !command.OutputComplete || command.ContextErr != nil || command.Signal != nil {
		return false
	}
	var envelope struct {
		Error struct {
			Domain   string
			Code     int
			UserInfo struct {
				Description struct {
					String string
				} `json:"NSLocalizedDescription"`
			}
		}
		Info struct {
			CommandType string
			Outcome     string
		}
	}
	return json.Unmarshal(command.Stdout, &envelope) == nil &&
		envelope.Info.CommandType == "devicectl.device.copy.from" && envelope.Info.Outcome == "failed" &&
		envelope.Error.Domain == "com.apple.dt.CoreDeviceError" && envelope.Error.Code == 7000 &&
		envelope.Error.UserInfo.Description.String == "Failed to retrieve the file node for "+agentControlContainer+"/"+name
}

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
	if e.directory != nil {
		d["directory"] = e.directory
	}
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
		d["platformErrors"] = mergeAgentControlPlatformCodes(agentControlPlatformCodes(command.Stdout), agentControlPlatformCodes(command.Stderr))
	}
	return d
}

type agentControlPlatformCode struct {
	Domain string `json:"domain"`
	Code   int64  `json:"code"`
}

func agentControlPlatformCodes(raw []byte) []agentControlPlatformCode {
	result := []agentControlPlatformCode{}
	walkAgentControlNSError(raw, func(code agentControlPlatformCode) bool {
		for _, old := range result {
			if old == code {
				return false
			}
		}
		result = append(result, code)
		return len(result) >= 8
	})
	return result
}

// Inspect both command channels before bounded merging. Interleave them so an
// outer stdout envelope cannot hide a separate stderr error tree.
func mergeAgentControlPlatformCodes(stdout, stderr []agentControlPlatformCode) []agentControlPlatformCode {
	result := []agentControlPlatformCode{}
	seen := map[agentControlPlatformCode]bool{}
	for i := 0; (i < len(stdout) || i < len(stderr)) && len(result) < 8; i++ {
		for _, channel := range [][]agentControlPlatformCode{stdout, stderr} {
			if i < len(channel) && !seen[channel[i]] && len(result) < 8 {
				seen[channel[i]] = true
				result = append(result, channel[i])
			}
		}
	}
	return result
}

// CoreDevice encodes NSError causes as either objects or arrays. Traverse only
// the error envelope and standard underlying-error/userInfo links, never an
// arbitrary result/payload object. Returning true stops at a consumed fact.
func walkAgentControlNSError(raw []byte, visit func(agentControlPlatformCode) bool) {
	if len(raw) > 64<<10 {
		return
	}
	if !json.Valid(raw) {
		return
	}
	var walk func(json.RawMessage, int) bool
	walk = func(raw json.RawMessage, depth int) bool {
		if depth > 8 {
			return false
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) != 0 && raw[0] == '[' {
			var children []json.RawMessage
			if json.Unmarshal(raw, &children) != nil {
				return false
			}
			for _, child := range children {
				if walk(child, depth+1) {
					return true
				}
			}
			return false
		}
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) != nil {
			return false
		}
		var domain string
		var code int64
		if json.Unmarshal(object["domain"], &domain) == nil && json.Unmarshal(object["code"], &code) == nil && len(domain) <= 128 &&
			(domain == "NSPOSIXErrorDomain" || domain == "NSCocoaErrorDomain" || domain == "NSOSStatusErrorDomain" || domain == "NSMachErrorDomain" || domain == "NSURLErrorDomain" || strings.HasPrefix(domain, "com.apple.")) {
			valid := true
			for _, c := range domain {
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
					valid = false
					break
				}
			}
			if valid && visit(agentControlPlatformCode{domain, code}) {
				return true
			}
		}
		for _, key := range []string{"error", "underlyingError", "underlyingErrors", "NSUnderlyingError", "NSMultipleUnderlyingErrors", "userInfo"} {
			if child := object[key]; len(child) != 0 {
				if walk(child, depth+1) {
					return true
				}
			}
		}
		return false
	}
	walk(raw, 0)
}
