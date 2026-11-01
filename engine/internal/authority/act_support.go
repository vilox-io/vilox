package authority

import (
	"encoding/json"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
)

func validateActSupport(device contracts.Device, params map[string]any) error {
	support := device.Capabilities["act"].ActSupport
	if support == nil {
		return errors.New("NATIVE_ACT_SUPPORT_UNAVAILABLE")
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	var request struct {
		Target  contracts.NativeActTarget `json:"target"`
		Action  contracts.NativeActAction `json:"action"`
		Verify  contracts.NativeActVerify `json:"verify"`
		Capture string                    `json:"capture"`
	}
	if err := contracts.DecodeJSON(raw, &request); err != nil {
		return errors.New("NATIVE_ACT_REQUEST_INVALID")
	}
	if !containsString(support.Actions, request.Action.Kind) {
		return errors.New("NATIVE_ACT_ACTION_UNSUPPORTED")
	}
	if request.Action.Kind == "type" && !containsString(support.TypeModes, request.Action.Mode) {
		return errors.New("NATIVE_ACT_TYPE_MODE_UNSUPPORTED")
	}
	if request.Action.Kind == "key" && !containsString(support.Keys, request.Action.Key) {
		return errors.New("NATIVE_ACT_KEY_UNSUPPORTED")
	}
	verify := request.Verify.Kind
	if verify == "" {
		verify = "none"
	}
	if !containsString(support.VerifyKinds, verify) {
		return errors.New("NATIVE_ACT_VERIFY_UNSUPPORTED")
	}
	capture := request.Capture
	if capture == "" {
		capture = "none"
	}
	if !containsString(support.CaptureKinds, capture) {
		return errors.New("NATIVE_ACT_CAPTURE_UNSUPPORTED")
	}
	for _, selector := range []any{request.Target.Selector, request.Action.To.Selector, request.Action.Until, request.Verify.Selector} {
		if selector == nil {
			continue
		}
		if err := uiselect.ValidatePortable(selector); err != nil {
			return err
		}
		if err := validateActSelector(selector, support, device.Platform); err != nil {
			return err
		}
	}
	return nil
}

func validateActSelector(selector any, support *contracts.NativeActSupport, platform string) error {
	object := selector.(map[string]any)
	kind, _ := object["kind"].(string)
	if kind == "" {
		kind = "identity"
	}
	if !containsString(support.SelectorOperators, kind) {
		return errors.New("NATIVE_ACT_SELECTOR_OPERATOR_UNSUPPORTED")
	}
	for field, value := range object {
		switch field {
		case "kind", "index":
		case "locators":
			for _, child := range value.([]any) {
				if err := validateActSelector(child, support, platform); err != nil {
					return err
				}
			}
		case "ancestor", "locator", "has", "hasNot":
			if err := validateActSelector(value, support, platform); err != nil {
				return err
			}
		case "hasText", "hasNotText":
			if !containsString(support.SelectorFields, "text") {
				return errors.New("NATIVE_ACT_SELECTOR_FIELD_UNSUPPORTED")
			}
			if err := validateActText(value, "contains", support, platform); err != nil {
				return err
			}
		default:
			if !containsString(support.SelectorFields, field) {
				return errors.New("NATIVE_ACT_SELECTOR_FIELD_UNSUPPORTED")
			}
			if _, boolean := value.(bool); !boolean {
				if err := validateActText(value, "exact", support, platform); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
func validateActText(value any, literalMode string, support *contracts.NativeActSupport, platform string) error {
	mode := literalMode
	object, expression := value.(map[string]any)
	if expression {
		mode, _ = object["mode"].(string)
	}
	if !containsString(support.TextMatches, mode) {
		return errors.New("NATIVE_ACT_TEXT_MATCH_UNSUPPORTED")
	}
	if mode != "regex" {
		return nil
	}
	if support.RegexDialect != "re2-linear" {
		return errors.New("NATIVE_ACT_REGEX_UNSUPPORTED")
	}
	flags, _ := object["flags"].(string)
	for _, flag := range flags {
		if !containsString(support.RegexFlags, string(flag)) {
			return errors.New("NATIVE_ACT_REGEX_UNSUPPORTED")
		}
	}
	pattern, _ := object["pattern"].(string)
	if platform == "harmony" && !harmonyActRegex(pattern, flags) {
		return errors.New("NATIVE_ACT_REGEX_UNSUPPORTED")
	}
	return nil
}

// Harmony's advertised dialect is a strict linear RE2 subset. Mirror its
// device parser; Go's broader regexp compiler alone cannot prove support.
func harmonyActRegex(pattern, flags string) bool {
	if strings.Contains(flags, "m") {
		return false
	}
	inClass, quantifiers := false, 0
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		if c == '\\' {
			i++
			if i == len(pattern) {
				return false
			}
			escaped := pattern[i]
			if !strings.ContainsRune("tnrfvdDsSx\\.^$|?*+()[]{}", rune(escaped)) || escaped == 'S' && inClass {
				return false
			}
			if escaped == 'x' {
				if i+2 >= len(pattern) {
					return false
				}
				for j := 1; j <= 2; j++ {
					if !strings.ContainsRune("0123456789abcdefABCDEF", rune(pattern[i+j])) {
						return false
					}
				}
				i += 2
			}
			continue
		}
		if c == '[' {
			if inClass {
				return false
			}
			inClass = true
		} else if c == ']' {
			inClass = false
		} else if !inClass {
			if strings.ContainsRune("()|{}", rune(c)) {
				return false
			}
			if c == '*' || c == '+' || c == '?' {
				quantifiers++
				if quantifiers > 1 {
					return false
				}
			}
		}
	}
	return quantifiers == 0 || strings.HasPrefix(pattern, "^")
}
