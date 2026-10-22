package authority

import (
	"dev.vilox/engine/internal/contracts"
	"errors"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

var ErrUIHierarchyUnavailable = errors.New("UI_HIERARCHY_UNAVAILABLE")
var ErrSelectorFactsUnavailable = errors.New("SELECTOR_FACTS_UNAVAILABLE")

// SelectorResolution contains only certain matches from this actual capture.
// Complete is false when an unknown fact or incomplete scope could change the
// answer. Consumers must not turn that state into absence, a count, or permission
// to dispatch an input.
type SelectorResolution struct {
	Nodes              []contracts.UINode
	Complete           bool
	UnavailableReasons []string
}

type selectorTruth uint8

const (
	selectorFalse selectorTruth = iota
	selectorUnknown
	selectorTrue
)

func selectorAnd(a, b selectorTruth) selectorTruth {
	if a == selectorFalse || b == selectorFalse {
		return selectorFalse
	}
	if a == selectorUnknown || b == selectorUnknown {
		return selectorUnknown
	}
	return selectorTrue
}
func selectorOr(a, b selectorTruth) selectorTruth {
	if a == selectorTrue || b == selectorTrue {
		return selectorTrue
	}
	if a == selectorUnknown || b == selectorUnknown {
		return selectorUnknown
	}
	return selectorFalse
}
func selectorNot(a selectorTruth) selectorTruth {
	if a == selectorUnknown {
		return a
	}
	if a == selectorTrue {
		return selectorFalse
	}
	return selectorTrue
}

type selectorText struct {
	mode, value string
	regex       *regexp.Regexp
}
type selectorPredicate struct {
	field   string
	text    *selectorText
	boolean *bool
}
type selectorExpression struct {
	kind                           string
	predicates                     []selectorPredicate
	children                       []*selectorExpression
	ancestor, locator, has, hasNot *selectorExpression
	hasText, hasNotText            *selectorText
	index                          int
	anchored, hierarchy            bool
}
type selectorParser struct{ nodes int }

func selectorFailure(code string) error { return errors.New(code) }

func parseSelectorText(value any, contains bool) (*selectorText, error) {
	if literal, ok := value.(string); ok {
		if len(literal) > contracts.SelectorTextBytes || !utf8.ValidString(literal) || utf8.RuneCountInString(literal) > 4096 {
			return nil, selectorFailure("SELECTOR_TEXT_BUDGET")
		}
		mode := "exact"
		if contains {
			mode = "contains"
		}
		return &selectorText{mode: mode, value: literal}, nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, selectorFailure("SELECTOR_TEXT_INVALID")
	}
	mode, _ := object["mode"].(string)
	if mode == "contains" {
		text, ok := object["value"].(string)
		if !ok || len(object) != 2 || len(text) > contracts.SelectorTextBytes || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 4096 {
			return nil, selectorFailure("SELECTOR_TEXT_INVALID")
		}
		return &selectorText{mode: mode, value: text}, nil
	}
	if mode != "regex" || len(object) < 2 || len(object) > 3 {
		return nil, selectorFailure("SELECTOR_TEXT_INVALID")
	}
	for key := range object {
		if key != "mode" && key != "pattern" && key != "flags" {
			return nil, selectorFailure("SELECTOR_TEXT_INVALID")
		}
	}
	pattern, ok := object["pattern"].(string)
	if !ok || len(pattern) > contracts.SelectorPatternBytes || !utf8.ValidString(pattern) {
		return nil, selectorFailure("SELECTOR_REGEX_INVALID")
	}
	flags := ""
	if raw, exists := object["flags"]; exists {
		var valid bool
		flags, valid = raw.(string)
		if !valid {
			return nil, selectorFailure("SELECTOR_REGEX_INVALID")
		}
	}
	if flags != "" && flags != "i" && flags != "m" && flags != "s" && flags != "im" && flags != "is" && flags != "ms" && flags != "ims" {
		return nil, selectorFailure("SELECTOR_REGEX_FLAGS_INVALID")
	}
	if flags != "" {
		pattern = "(?" + flags + ")" + pattern
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, selectorFailure("SELECTOR_REGEX_INVALID")
	}
	return &selectorText{mode: mode, regex: compiled}, nil
}

func (p *selectorParser) parse(value any, depth int) (*selectorExpression, error) {
	p.nodes++
	if depth > contracts.SelectorDepth || p.nodes > contracts.SelectorNodes {
		return nil, selectorFailure("SELECTOR_EXPRESSION_BUDGET")
	}
	object, ok := value.(map[string]any)
	if !ok || len(object) == 0 {
		return nil, selectorFailure("SELECTOR_INVALID")
	}
	expression := &selectorExpression{}
	if raw, compound := object["kind"]; compound {
		kind, ok := raw.(string)
		if !ok {
			return nil, selectorFailure("SELECTOR_INVALID")
		}
		expression.kind = kind
		allowed := map[string]bool{"kind": true}
		child := func(key string) (*selectorExpression, error) {
			allowed[key] = true
			return p.parse(object[key], depth+1)
		}
		var err error
		switch kind {
		case "and", "or":
			allowed["locators"] = true
			values, valid := object["locators"].([]any)
			if !valid || len(values) < 2 || len(values) > 16 {
				return nil, selectorFailure("SELECTOR_INVALID")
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
		case "nth":
			expression.locator, err = child("locator")
			if err != nil {
				return nil, err
			}
			allowed["index"] = true
			index, ok := selectorInteger(object["index"])
			if !ok || index < -10000 || index > 10000 {
				return nil, selectorFailure("SELECTOR_INDEX_INVALID")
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
					parsed, e := parseSelectorText(raw, true)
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
				return nil, selectorFailure("SELECTOR_FILTER_EMPTY")
			}
		default:
			return nil, selectorFailure("SELECTOR_KIND_INVALID")
		}
		for key := range object {
			if !allowed[key] {
				return nil, selectorFailure("SELECTOR_INVALID")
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
		predicate := selectorPredicate{field: key}
		switch key {
		case "id", "nodeId", "class", "package", "role":
			text, ok := object[key].(string)
			if !ok || text == "" || len(text) > contracts.SelectorTextBytes || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 4096 {
				return nil, selectorFailure("SELECTOR_IDENTITY_INVALID")
			}
			predicate.text = &selectorText{mode: "exact", value: text}
			if key == "nodeId" {
				expression.anchored = true
			}
		case "text", "label", "placeholder", "hint":
			parsed, err := parseSelectorText(object[key], false)
			if err != nil {
				return nil, err
			}
			predicate.text = parsed
		case "enabled", "visible", "clickable", "checked", "focused", "scrollable", "selected", "editable":
			boolean, ok := object[key].(bool)
			if !ok {
				return nil, selectorFailure("SELECTOR_STATE_INVALID")
			}
			predicate.boolean = &boolean
		default:
			return nil, selectorFailure("SELECTOR_FIELD_INVALID")
		}
		expression.predicates = append(expression.predicates, predicate)
	}
	return expression, nil
}

func selectorInteger(value any) (int, bool) {
	number, valid := contracts.JSONInteger(value)
	if valid && number >= -10000 && number <= 10000 {
		return int(number), true
	}
	return 0, false
}

// ValidateSelector compiles the exact same bounded expression used at runtime.
// Collection/freeze may call it without a device; it never reads platform state.
func ValidateSelector(value any) error { _, err := (&selectorParser{}).parse(value, 1); return err }

// ValidatePortableSelector checks syntax and excludes capture-local identity.
// It does not assert that the App's business data or meaning stays unchanged.
func ValidatePortableSelector(value any) error {
	expression, err := (&selectorParser{}).parse(value, 1)
	if err != nil {
		return err
	}
	var captureLocal func(*selectorExpression) bool
	captureLocal = func(node *selectorExpression) bool {
		if node == nil {
			return false
		}
		for _, predicate := range node.predicates {
			if predicate.field == "nodeId" {
				return true
			}
		}
		for _, child := range node.children {
			if captureLocal(child) {
				return true
			}
		}
		return captureLocal(node.ancestor) || captureLocal(node.locator) || captureLocal(node.has) || captureLocal(node.hasNot)
	}
	if captureLocal(expression) {
		return selectorFailure("SELECTOR_CAPTURE_REFERENCE_FORBIDDEN")
	}
	return nil
}

type selectorSet struct {
	values  []selectorTruth
	outside selectorTruth
}
type selectorEvaluator struct {
	nodes           []contracts.UINode
	parents         []int
	complete        bool
	work, textBytes int
	reasons         map[string]bool
}

func (e *selectorEvaluator) tick() error {
	e.work++
	if e.work > contracts.SelectorEvaluationNodes {
		return selectorFailure("SELECTOR_EVALUATION_BUDGET")
	}
	return nil
}
func (e *selectorEvaluator) unavailable(reason string) selectorTruth {
	e.reasons[reason] = true
	return selectorUnknown
}
func (e *selectorEvaluator) blank() selectorSet {
	return selectorSet{values: make([]selectorTruth, len(e.nodes))}
}
func (e *selectorEvaluator) textMatch(text string, matcher *selectorText) (selectorTruth, error) {
	e.textBytes += len(text)
	if e.textBytes > contracts.SelectorEvaluationTextBytes {
		return selectorUnknown, selectorFailure("SELECTOR_EVALUATION_BUDGET")
	}
	matched := false
	switch matcher.mode {
	case "exact":
		matched = text == matcher.value
	case "contains":
		matched = strings.Contains(text, matcher.value)
	case "regex":
		matched = matcher.regex.MatchString(text)
	}
	if matched {
		return selectorTrue, nil
	}
	return selectorFalse, nil
}
func (e *selectorEvaluator) predicate(node contracts.UINode, predicate selectorPredicate) (selectorTruth, error) {
	if err := e.tick(); err != nil {
		return selectorUnknown, err
	}
	for _, field := range node.UnavailableFields {
		if field == predicate.field {
			return e.unavailable("ATTRIBUTE_UNAVAILABLE:" + field), nil
		}
	}
	var text string
	var known = true
	var boolean *bool
	switch predicate.field {
	case "id":
		text = node.ID
	case "nodeId":
		text = node.NodeID
	case "class":
		text = node.Class
	case "package":
		text = node.Package
	case "text":
		text = node.Text
		known = !node.Sensitive
	case "label":
		known = node.Label != nil
		if known {
			text = *node.Label
		}
	case "placeholder":
		known = node.Placeholder != nil
		if known {
			text = *node.Placeholder
		}
	case "hint":
		known = node.Hint != nil
		if known {
			text = *node.Hint
		}
	case "role":
		known = node.Role != nil
		if known {
			text = *node.Role
		}
	case "enabled":
		boolean = &node.Enabled
	case "clickable":
		boolean = &node.Clickable
	case "visible":
		boolean = node.Visible
	case "checked":
		boolean = node.Checked
	case "focused":
		boolean = node.Focused
	case "scrollable":
		boolean = node.Scrollable
	case "selected":
		boolean = node.Selected
	case "editable":
		boolean = node.Editable
	}
	if predicate.boolean != nil {
		if boolean == nil {
			return e.unavailable("ATTRIBUTE_UNAVAILABLE:" + predicate.field), nil
		}
		if *boolean == *predicate.boolean {
			return selectorTrue, nil
		}
		return selectorFalse, nil
	}
	if !known {
		return e.unavailable("ATTRIBUTE_UNAVAILABLE:" + predicate.field), nil
	}
	if len(text) > contracts.SelectorTextBytes || !utf8.ValidString(text) {
		return e.unavailable("ATTRIBUTE_TEXT_BUDGET:" + predicate.field), nil
	}
	return e.textMatch(text, predicate.text)
}
func (e *selectorEvaluator) descendants(parent int, domain []int) ([]int, error) {
	result := []int{}
	for _, index := range domain {
		if err := e.tick(); err != nil {
			return nil, err
		}
		for p := e.parents[index]; p >= 0; p = e.parents[p] {
			if err := e.tick(); err != nil {
				return nil, err
			}
			if p == parent {
				result = append(result, index)
				break
			}
		}
	}
	return result, nil
}
func selectorExists(set selectorSet, domain []int) selectorTruth {
	value := set.outside
	for _, index := range domain {
		value = selectorOr(value, set.values[index])
	}
	return value
}
func (e *selectorEvaluator) evaluate(expression *selectorExpression, domain []int, complete bool) (selectorSet, error) {
	if err := e.tick(); err != nil {
		return selectorSet{}, err
	}
	result := e.blank()
	if !complete && !expression.anchored {
		result.outside = e.unavailable("TREE_COMPLETENESS_UNAVAILABLE")
	}
	switch expression.kind {
	case "":
		for _, index := range domain {
			value := selectorTrue
			for _, predicate := range expression.predicates {
				matched, err := e.predicate(e.nodes[index], predicate)
				if err != nil {
					return result, err
				}
				value = selectorAnd(value, matched)
				if value == selectorFalse {
					break
				}
			}
			result.values[index] = value
		}
	case "and", "or":
		if expression.kind == "and" {
			for _, index := range domain {
				result.values[index] = selectorTrue
			}
			result.outside = selectorTrue
		}
		for _, child := range expression.children {
			set, err := e.evaluate(child, domain, complete)
			if err != nil {
				return result, err
			}
			for _, index := range domain {
				if err := e.tick(); err != nil {
					return result, err
				}
				if expression.kind == "and" {
					result.values[index] = selectorAnd(result.values[index], set.values[index])
				} else {
					result.values[index] = selectorOr(result.values[index], set.values[index])
				}
			}
			if expression.kind == "and" {
				result.outside = selectorAnd(result.outside, set.outside)
			} else {
				result.outside = selectorOr(result.outside, set.outside)
			}
		}
	case "nth":
		set, err := e.evaluate(expression.locator, domain, complete)
		if err != nil {
			return result, err
		}
		indices := []int{}
		certain := set.outside == selectorFalse
		for _, index := range domain {
			if err := e.tick(); err != nil {
				return result, err
			}
			if set.values[index] == selectorTrue {
				indices = append(indices, index)
			}
			if set.values[index] == selectorUnknown {
				certain = false
			}
		}
		if !certain {
			for _, index := range domain {
				if set.values[index] != selectorFalse {
					result.values[index] = selectorUnknown
				}
			}
			result.outside = selectorUnknown
			e.unavailable("MATCH_SET_INCOMPLETE")
			return result, nil
		}
		result.outside = selectorFalse
		index := expression.index
		if index < 0 {
			index += len(indices)
		}
		if index >= 0 && index < len(indices) {
			result.values[indices[index]] = selectorTrue
		}
	case "descendant":
		ancestors, err := e.evaluate(expression.ancestor, domain, complete)
		if err != nil {
			return result, err
		}
		children, err := e.evaluate(expression.locator, domain, complete)
		if err != nil {
			return result, err
		}
		result.outside = children.outside
		for _, index := range domain {
			if children.values[index] == selectorFalse {
				continue
			}
			ancestor := selectorFalse
			for parent := e.parents[index]; parent >= 0; parent = e.parents[parent] {
				if err := e.tick(); err != nil {
					return result, err
				}
				ancestor = selectorOr(ancestor, ancestors.values[parent])
			}
			if !complete && ancestor != selectorTrue {
				ancestor = e.unavailable("HIERARCHY_SCOPE_INCOMPLETE")
			}
			result.values[index] = selectorAnd(children.values[index], ancestor)
		}
	case "filter":
		base, err := e.evaluate(expression.locator, domain, complete)
		if err != nil {
			return result, err
		}
		result = base
		for _, index := range domain {
			if result.values[index] == selectorFalse {
				continue
			}
			descendants, err := e.descendants(index, domain)
			if err != nil {
				return result, err
			}
			for _, condition := range []struct {
				expression *selectorExpression
				negative   bool
			}{{expression.has, false}, {expression.hasNot, true}} {
				if condition.expression == nil {
					continue
				}
				set, err := e.evaluate(condition.expression, descendants, complete)
				if err != nil {
					return result, err
				}
				value := selectorExists(set, descendants)
				if condition.negative {
					value = selectorNot(value)
				}
				result.values[index] = selectorAnd(result.values[index], value)
			}
			if expression.hasText != nil || expression.hasNotText != nil {
				value := selectorTrue
				parts := []string{}
				bytes := -1
				if !complete {
					value = e.unavailable("TEXT_SCOPE_INCOMPLETE")
				}
				for _, position := range append([]int{index}, descendants...) {
					node := e.nodes[position]
					available := !node.Sensitive
					for _, field := range node.UnavailableFields {
						if field == "text" {
							available = false
						}
					}
					if !available || len(node.Text) > contracts.SelectorTextBytes || !utf8.ValidString(node.Text) {
						value = e.unavailable("ATTRIBUTE_UNAVAILABLE:text")
					}
					if err := e.tick(); err != nil {
						return result, err
					}
					parts = append(parts, node.Text)
					bytes += len(node.Text) + 1
				}
				if value == selectorTrue {
					if bytes > contracts.SelectorEvaluationTextBytes-e.textBytes {
						return result, selectorFailure("SELECTOR_EVALUATION_BUDGET")
					}
					text := strings.Join(parts, " ")
					for _, condition := range []struct {
						matcher  *selectorText
						negative bool
					}{{expression.hasText, false}, {expression.hasNotText, true}} {
						if condition.matcher == nil {
							continue
						}
						matched, err := e.textMatch(text, condition.matcher)
						if err != nil {
							return result, err
						}
						if condition.negative {
							matched = selectorNot(matched)
						}
						value = selectorAnd(value, matched)
					}
				}
				result.values[index] = selectorAnd(result.values[index], value)
			}
		}
	}
	return result, nil
}

// ResolveSelector is the sole native Selector interpreter. Tree order and
// ancestry are taken from the capture, never inferred from geometry or text.
func ResolveSelector(observation contracts.Observation, selector any) (SelectorResolution, error) {
	resolution := SelectorResolution{Nodes: []contracts.UINode{}, UnavailableReasons: []string{}}
	if observation.TreeStructure != "hierarchical" && observation.TreeStructure != "flat" {
		return resolution, selectorFailure("NATIVE_TREE_STRUCTURE_INVALID")
	}
	expression, err := (&selectorParser{}).parse(selector, 1)
	if err != nil {
		return resolution, err
	}
	if expression.hierarchy && observation.TreeStructure != "hierarchical" {
		return resolution, ErrUIHierarchyUnavailable
	}
	e := &selectorEvaluator{complete: observation.TreeComplete != nil && *observation.TreeComplete, reasons: map[string]bool{}}
	seen := map[string]bool{}
	var flatten func([]contracts.UINode, int, int) error
	flatten = func(nodes []contracts.UINode, parent, depth int) error {
		if depth > 64 {
			return selectorFailure("NATIVE_TREE_BUDGET")
		}
		for _, node := range nodes {
			if len(e.nodes) >= 10000 || node.NodeID == "" || seen[node.NodeID] {
				return selectorFailure("NATIVE_NODE_IDENTITY_INVALID")
			}
			if observation.TreeStructure == "flat" && len(node.Children) > 0 {
				return selectorFailure("NATIVE_FLAT_TREE_HAS_DESCENDANTS")
			}
			seen[node.NodeID] = true
			index := len(e.nodes)
			e.nodes = append(e.nodes, node)
			e.parents = append(e.parents, parent)
			if err := flatten(node.Children, index, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err = flatten(observation.Tree, -1, 0); err != nil {
		return resolution, err
	}
	domain := make([]int, len(e.nodes))
	for index := range domain {
		domain[index] = index
	}
	set, err := e.evaluate(expression, domain, e.complete)
	if err != nil {
		return resolution, err
	}
	resolution.Complete = set.outside == selectorFalse
	for index, node := range e.nodes {
		if set.values[index] == selectorTrue {
			resolution.Nodes = append(resolution.Nodes, node)
		}
		if set.values[index] == selectorUnknown {
			resolution.Complete = false
		}
	}
	if !resolution.Complete {
		for reason := range e.reasons {
			resolution.UnavailableReasons = append(resolution.UnavailableReasons, reason)
		}
		sort.Strings(resolution.UnavailableReasons)
	}
	return resolution, nil
}
