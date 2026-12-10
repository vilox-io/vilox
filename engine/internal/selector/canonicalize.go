package selector

import (
	"errors"
	"unicode/utf8"

	"github.com/vilox-io/vilox/engine/contracts"
)

func canonicalTextLiteral(value string) (string, error) {
	if len(value) > contracts.SelectorTextBytes || !utf8.ValidString(value) || utf8.RuneCountInString(value) > 4096 {
		return "", errors.New("SELECTOR_TEXT_BUDGET")
	}
	return value, nil
}

func canonicalTextMatch(value any) (any, error) {
	if literal, ok := value.(string); ok {
		return canonicalTextLiteral(literal)
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("SELECTOR_TEXT_INVALID")
	}
	if len(object) == 1 {
		if contains, exists := object["contains"]; exists {
			literal, ok := contains.(string)
			if !ok {
				return nil, errors.New("SELECTOR_TEXT_INVALID")
			}
			text, err := canonicalTextLiteral(literal)
			if err != nil {
				return nil, err
			}
			return map[string]any{"mode": "contains", "value": text}, nil
		}
	}
	return object, nil
}

func canonicalizeInto(value any) {
	if array, ok := value.([]any); ok {
		for _, child := range array {
			canonicalizeInto(child)
		}
		return
	}
	object, ok := value.(map[string]any)
	if !ok {
		return
	}
	for key, child := range object {
		if key == "text" || key == "label" || key == "placeholder" || key == "hint" || key == "hasText" || key == "hasNotText" {
			canonical, err := canonicalTextMatch(child)
			if err == nil {
				object[key] = canonical
			}
			continue
		}
		canonicalizeInto(child)
	}
}

// Canonicalize normalizes manual selector input representation once at the
// authority boundary. In particular, the CLI shorthand
// {"text":{"contains":"..."}} becomes the shared native TextMatch
// {"mode":"contains","value":"..."}; structural and semantic validation stays
// in the existing Selector parser/schema rather than being duplicated here.
func Canonicalize(selector any) (any, error) {
	object, ok := selector.(map[string]any)
	if !ok {
		return nil, errors.New("SELECTOR_INVALID")
	}
	canonicalizeInto(object)
	_, err := (&parser{}).parse(selector, 1)
	if err != nil {
		return nil, err
	}
	return selector, nil
}
