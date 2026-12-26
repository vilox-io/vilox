// Package selector compiles and evaluates bounded selectors against immutable UI captures.
package selector

import (
	"errors"
	"regexp"
	"sort"
	"unicode/utf8"

	"github.com/vilox-io/vilox/engine/contracts"
)

type textMatcher struct {
	mode, value string
	regex       *regexp.Regexp
}
type predicate struct {
	field   string
	text    *textMatcher
	boolean *bool
}
type expressionNode struct {
	kind                                   string
	predicates                             []predicate
	children                               []*expressionNode
	ancestor, parent, locator, has, hasNot *expressionNode
	match                                  *expressionNode
	hasText, hasNotText                    *textMatcher
	index                                  int
	direction                              string
	hasIndex                               bool
	anchored, hierarchy                    bool
}
type parser struct{ nodes int }

func parseText(value any, contains bool) (*textMatcher, error) {
	if literal, ok := value.(string); ok {
		if len(literal) > contracts.SelectorTextBytes || !utf8.ValidString(literal) || utf8.RuneCountInString(literal) > 4096 {
			return nil, errors.New("SELECTOR_TEXT_BUDGET")
		}
		mode := "exact"
		if contains {
			mode = "contains"
		}
		return &textMatcher{mode: mode, value: literal}, nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("SELECTOR_TEXT_INVALID")
	}
	mode, _ := object["mode"].(string)
	if mode == "contains" {
		text, ok := object["value"].(string)
		if !ok || len(object) != 2 || len(text) > contracts.SelectorTextBytes || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 4096 {
			return nil, errors.New("SELECTOR_TEXT_INVALID")
		}
		return &textMatcher{mode: mode, value: text}, nil
	}
	if mode != "regex" || len(object) < 2 || len(object) > 3 {
		return nil, errors.New("SELECTOR_TEXT_INVALID")
	}
	for key := range object {
		if key != "mode" && key != "pattern" && key != "flags" {
			return nil, errors.New("SELECTOR_TEXT_INVALID")
		}
	}
	pattern, ok := object["pattern"].(string)
	if !ok || len(pattern) > contracts.SelectorPatternBytes || !utf8.ValidString(pattern) {
		return nil, errors.New("SELECTOR_REGEX_INVALID")
	}
	flags := ""
	if raw, exists := object["flags"]; exists {
		var valid bool
		flags, valid = raw.(string)
		if !valid {
			return nil, errors.New("SELECTOR_REGEX_INVALID")
		}
	}
	if flags != "" && flags != "i" && flags != "m" && flags != "s" && flags != "im" && flags != "is" && flags != "ms" && flags != "ims" {
		return nil, errors.New("SELECTOR_REGEX_FLAGS_INVALID")
	}
	if flags != "" {
		pattern = "(?" + flags + ")" + pattern
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, errors.New("SELECTOR_REGEX_INVALID")
	}
	return &textMatcher{mode: mode, regex: compiled}, nil
}

func (p *parser) parse(value any, depth int) (*expressionNode, error) {
	p.nodes++
	if depth > contracts.SelectorDepth || p.nodes > contracts.SelectorNodes {
		return nil, errors.New("SELECTOR_EXPRESSION_BUDGET")
	}
	object, ok := value.(map[string]any)
	if !ok || len(object) == 0 {
		return nil, errors.New("SELECTOR_INVALID")
	}
	expression := &expressionNode{}
	if raw, compound := object["kind"]; compound {
		kind, ok := raw.(string)
		if !ok {
			return nil, errors.New("SELECTOR_INVALID")
		}
		expression.kind = kind
		allowed := map[string]bool{"kind": true}
		child := func(key string) (*expressionNode, error) {
			allowed[key] = true
			return p.parse(object[key], depth+1)
		}
		var err error
		switch kind {
		case "and", "or":
			allowed["locators"] = true
			values, valid := object["locators"].([]any)
			if !valid || len(values) < 2 || len(values) > 16 {
				return nil, errors.New("SELECTOR_INVALID")
			}
			expression.anchored = kind == "or"
			for _, value := range values {
				parsed, e := p.parse(value, depth+1)
				if e != nil {
					return nil, e
				}
				expression.children = append(expression.children, parsed)
				expression.hierarchy = expression.hierarchy || parsed.hierarchy
				if kind == "and" {
					expression.anchored = expression.anchored || parsed.anchored
				} else {
					expression.anchored = expression.anchored && parsed.anchored
				}
			}
		case "descendant":
			expression.ancestor, err = child("ancestor")
			if err != nil {
				return nil, err
			}
			expression.locator, err = child("locator")
			if err != nil {
				return nil, err
			}
			expression.hierarchy = true
			expression.anchored = expression.locator.anchored
		case "child":
			expression.parent, err = child("parent")
			if err != nil {
				return nil, err
			}
			expression.locator, err = child("locator")
			if err != nil {
				return nil, err
			}
			if _, exists := object["index"]; exists {
				allowed["index"] = true
				index, ok := integer(object["index"])
				if !ok || index < -10000 || index > 10000 {
					return nil, errors.New("SELECTOR_INDEX_INVALID")
				}
				expression.index = index
				expression.hasIndex = true
			}
			expression.hierarchy = true
			expression.anchored = expression.locator.anchored
		case "ancestor", "sibling":
			expression.locator, err = child("locator")
			if err != nil {
				return nil, err
			}
			if kind == "sibling" {
				allowed["direction"] = true
				raw, exists := object["direction"]
				if !exists {
					return nil, errors.New("SELECTOR_INVALID")
				}
				direction, ok := raw.(string)
				if !ok {
					return nil, errors.New("SELECTOR_INVALID")
				}
				if direction != "following" && direction != "preceding" {
					return nil, errors.New("SELECTOR_DIRECTION_INVALID")
				}
				expression.direction = direction
			}
			if _, exists := object["match"]; exists {
				expression.match, err = child("match")
				if err != nil {
					return nil, err
				}
			}
			if _, exists := object["index"]; exists {
				allowed["index"] = true
				index, ok := integer(object["index"])
				if !ok {
					return nil, errors.New("SELECTOR_INDEX_INVALID")
				}
				expression.index = index
				expression.hasIndex = true
			}
			expression.hierarchy = true
		case "nth":
			expression.locator, err = child("locator")
			if err != nil {
				return nil, err
			}
			allowed["index"] = true
			index, ok := integer(object["index"])
			if !ok || index < -10000 || index > 10000 {
				return nil, errors.New("SELECTOR_INDEX_INVALID")
			}
			expression.index = index
			expression.hierarchy = expression.locator.hierarchy
			expression.anchored = expression.locator.anchored
		case "filter":
			expression.locator, err = child("locator")
			if err != nil {
				return nil, err
			}
			expression.anchored = expression.locator.anchored
			expression.hierarchy = true
			conditions := 0
			for _, key := range []string{"has", "hasNot"} {
				if _, exists := object[key]; !exists {
					continue
				}
				conditions++
				parsed, e := child(key)
				if e != nil {
					return nil, e
				}
				if key == "has" {
					expression.has = parsed
				} else {
					expression.hasNot = parsed
				}
			}
			for _, key := range []string{"hasText", "hasNotText"} {
				if raw, exists := object[key]; exists {
					allowed[key] = true
					conditions++
					parsed, e := parseText(raw, true)
					if e != nil {
						return nil, e
					}
					if key == "hasText" {
						expression.hasText = parsed
					} else {
						expression.hasNotText = parsed
					}
				}
			}
			if conditions == 0 {
				return nil, errors.New("SELECTOR_FILTER_EMPTY")
			}
		default:
			return nil, errors.New("SELECTOR_KIND_INVALID")
		}
		for key := range object {
			if !allowed[key] {
				return nil, errors.New("SELECTOR_INVALID")
			}
		}
		return expression, nil
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		predicate := predicate{field: key}
		switch key {
		case "id", "nodeId", "class", "typeName", "package", "role":
			text, ok := object[key].(string)
			if !ok || text == "" || len(text) > contracts.SelectorTextBytes || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 4096 {
				return nil, errors.New("SELECTOR_IDENTITY_INVALID")
			}
			predicate.text = &textMatcher{mode: "exact", value: text}
			if key == "nodeId" {
				expression.anchored = true
			}
		case "text", "label", "placeholder", "hint":
			parsed, err := parseText(object[key], false)
			if err != nil {
				return nil, err
			}
			predicate.text = parsed
		case "enabled", "visible", "clickable", "checked", "focused", "scrollable", "selected", "editable":
			boolean, ok := object[key].(bool)
			if !ok {
				return nil, errors.New("SELECTOR_STATE_INVALID")
			}
			predicate.boolean = &boolean
		default:
			return nil, errors.New("SELECTOR_FIELD_INVALID")
		}
		expression.predicates = append(expression.predicates, predicate)
	}
	return expression, nil
}

func integer(value any) (int, bool) {
	number, valid := contracts.JSONInteger(value)
	if valid && number >= -10000 && number <= 10000 {
		return int(number), true
	}
	return 0, false
}
