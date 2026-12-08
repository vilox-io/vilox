package ios

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/providers"
)

// platformInstallError keeps the actual installer diagnostic while preserving
// the original command error for cancellation, deadline and unknown-result
// handling. A timeout or truncated stream is not a confirmed platform refusal.
func platformInstallError(code string, cause error) error {
	detail := platformInstallFailureDetail(cause)
	if code == "" {
		if detail == "" {
			return cause
		}
		code = cause.Error()
		if end := strings.IndexAny(code, ": \n\r\t"); end >= 0 {
			code = code[:end]
		}
		return fmt.Errorf("%s: %s (%w)", code, detail, cause)
	}
	if detail == "" {
		return fmt.Errorf("%s: %w", code, cause)
	}
	return fmt.Errorf("%s: %s (%w)", code, detail, cause)
}

func platformInstallFailureDetail(cause error) string {
	var failure *providers.CommandError
	if !errors.As(cause, &failure) || failure.ContextErr != nil || failure.Signal != nil || !failure.OutputComplete {
		return ""
	}
	if detail := devicectlFailureDetail(failure.Stdout); detail != "" {
		return detail
	}
	if detail := cleanPlatformMessage(failure.Stderr); detail != "" {
		return detail
	}
	return cleanPlatformMessage(failure.Stdout)
}

// CoreDevice reports the user-visible reason inside its structured error tree.
// Read only that tree, then fall back to stderr/raw output.
func devicectlFailureDetail(raw []byte) string {
	if len(raw) == 0 || len(raw) > 64<<10 || !json.Valid(raw) {
		return ""
	}
	var root map[string]any
	if json.Unmarshal(raw, &root) != nil {
		return ""
	}
	value, ok := root["error"]
	if !ok {
		return ""
	}
	return platformErrorTreeText(value, 0)
}

func platformErrorTreeText(value any, depth int) string {
	if depth > 8 {
		return ""
	}
	switch object := value.(type) {
	case map[string]any:
		for _, key := range []string{"NSLocalizedDescription", "NSLocalizedFailureReason", "NSLocalizedRecoverySuggestion"} {
			if text, ok := object[key].(string); ok {
				if detail := cleanPlatformMessage([]byte(text)); detail != "" {
					return detail
				}
			}
		}
		for _, key := range []string{"error", "underlyingError", "underlyingErrors", "NSUnderlyingError", "NSMultipleUnderlyingErrors", "userInfo"} {
			if child, ok := object[key]; ok {
				if detail := platformErrorTreeText(child, depth+1); detail != "" {
					return detail
				}
			}
		}
		for _, key := range []string{"message", "reason", "description"} {
			if text, ok := object[key].(string); ok {
				if detail := cleanPlatformMessage([]byte(text)); detail != "" {
					return detail
				}
			}
		}
	case []any:
		for _, child := range object {
			if detail := platformErrorTreeText(child, depth+1); detail != "" {
				return detail
			}
		}
	}
	return ""
}

func cleanPlatformMessage(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return ""
	}
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 2048 {
		text = text[:2048]
	}
	return text
}
