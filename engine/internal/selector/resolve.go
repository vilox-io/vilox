package selector

import (
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	"dev.vilox/engine/internal/contracts"
)

var ErrHierarchyUnavailable = errors.New("UI_HIERARCHY_UNAVAILABLE")
var ErrFactsUnavailable = errors.New("SELECTOR_FACTS_UNAVAILABLE")

// Resolution contains only certain matches from this actual capture.
// Complete is false when an unknown fact or incomplete scope could change the
// answer. Consumers must not turn that state into absence, a count, or permission
// to dispatch an input.
type Resolution struct {
	Nodes              []contracts.UINode
	Complete           bool
	UnavailableReasons []string
}

type truth uint8

const (
	selectorFalse truth = iota
	selectorUnknown
	selectorTrue
)

func selectorAnd(a, b truth) truth {
	if a == selectorFalse || b == selectorFalse {
		return selectorFalse
	}
	if a == selectorUnknown || b == selectorUnknown {
		return selectorUnknown
	}
	return selectorTrue
}
func selectorOr(a, b truth) truth {
	if a == selectorTrue || b == selectorTrue {
		return selectorTrue
	}
	if a == selectorUnknown || b == selectorUnknown {
		return selectorUnknown
	}
	return selectorFalse
}
func selectorNot(a truth) truth {
	if a == selectorUnknown {
		return a
	}
	if a == selectorTrue {
		return selectorFalse
	}
	return selectorTrue
}

type matchSet struct {
	values  []truth
	outside truth
}
type evaluator struct {
	nodes           []contracts.UINode
	parents         []int
	complete        bool
	work, textBytes int
	reasons         map[string]bool
}

func (e *evaluator) tick() error {
	e.work++
	if e.work > contracts.SelectorEvaluationNodes {
		return errors.New("SELECTOR_EVALUATION_BUDGET")
	}
	return nil
}
func (e *evaluator) unavailable(reason string) truth {
	e.reasons[reason] = true
	return selectorUnknown
}
func (e *evaluator) blank() matchSet {
	return matchSet{values: make([]truth, len(e.nodes))}
}
func (e *evaluator) textMatch(text string, matcher *textMatcher) (truth, error) {
	e.textBytes += len(text)
	if e.textBytes > contracts.SelectorEvaluationTextBytes {
		return selectorUnknown, errors.New("SELECTOR_EVALUATION_BUDGET")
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
func (e *evaluator) predicate(node contracts.UINode, predicate predicate) (truth, error) {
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
		known = true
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
func (e *evaluator) descendants(parent int, domain []int) ([]int, error) {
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
func selectorExists(set matchSet, domain []int) truth {
	value := set.outside
	for _, index := range domain {
		value = selectorOr(value, set.values[index])
	}
	return value
}
func (e *evaluator) evaluate(expression *expressionNode, domain []int, complete bool) (matchSet, error) {
	if err := e.tick(); err != nil {
		return matchSet{}, err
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
				expression *expressionNode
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
					available := true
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
						return result, errors.New("SELECTOR_EVALUATION_BUDGET")
					}
					text := strings.Join(parts, " ")
					for _, condition := range []struct {
						matcher  *textMatcher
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

// Resolve is the sole native Selector interpreter. Tree order and
// ancestry are taken from the capture, never inferred from geometry or text.
func Resolve(observation contracts.Observation, selector any) (Resolution, error) {
	resolution := Resolution{Nodes: []contracts.UINode{}, UnavailableReasons: []string{}}
	if observation.TreeStructure != "hierarchical" && observation.TreeStructure != "flat" {
		return resolution, errors.New("NATIVE_TREE_STRUCTURE_INVALID")
	}
	expression, err := (&parser{}).parse(selector, 1)
	if err != nil {
		return resolution, err
	}
	if expression.hierarchy && observation.TreeStructure != "hierarchical" {
		return resolution, ErrHierarchyUnavailable
	}
	e := &evaluator{complete: observation.TreeComplete != nil && *observation.TreeComplete, reasons: map[string]bool{}}
	seen := map[string]bool{}
	var flatten func([]contracts.UINode, int, int) error
	flatten = func(nodes []contracts.UINode, parent, depth int) error {
		if depth > 64 {
			return errors.New("NATIVE_TREE_BUDGET")
		}
		for _, node := range nodes {
			if len(e.nodes) >= 10000 || node.NodeID == "" || seen[node.NodeID] {
				return errors.New("NATIVE_NODE_IDENTITY_INVALID")
			}
			if observation.TreeStructure == "flat" && len(node.Children) > 0 {
				return errors.New("NATIVE_FLAT_TREE_HAS_DESCENDANTS")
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
