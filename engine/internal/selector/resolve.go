package selector

import (
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/vilox-io/vilox/engine/contracts"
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
	children        [][]int
	roots           []int
	all             []int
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
	value, known := Attribute(node, predicate.field)
	if !known {
		return e.unavailable("ATTRIBUTE_UNAVAILABLE:" + predicate.field), nil
	}
	if predicate.boolean != nil {
		boolean, ok := value.(bool)
		if !ok {
			return e.unavailable("ATTRIBUTE_UNAVAILABLE:" + predicate.field), nil
		}
		if boolean == *predicate.boolean {
			return selectorTrue, nil
		}
		return selectorFalse, nil
	}
	text, ok := value.(string)
	if !ok {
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

func (e *evaluator) allNodes() []int {
	if e.all == nil {
		e.all = make([]int, len(e.nodes))
		for index := range e.all {
			e.all[index] = index
		}
	}
	return e.all
}

func (e *evaluator) siblings(index int) []int {
	if parent := e.parents[index]; parent >= 0 {
		return e.children[parent]
	}
	return e.roots
}

func (e *evaluator) axisCandidates(anchor int, expression *expressionNode) ([]int, error) {
	candidates := []int{}
	if expression.kind == "ancestor" {
		for parent := e.parents[anchor]; parent >= 0; parent = e.parents[parent] {
			if err := e.tick(); err != nil {
				return nil, err
			}
			candidates = append(candidates, parent)
		}
		return candidates, nil
	}
	siblings := e.siblings(anchor)
	position := -1
	for index, sibling := range siblings {
		if err := e.tick(); err != nil {
			return nil, err
		}
		if sibling == anchor {
			position = index
			break
		}
	}
	if position < 0 {
		return candidates, nil
	}
	if expression.direction == "following" {
		for index := position + 1; index < len(siblings); index++ {
			if err := e.tick(); err != nil {
				return nil, err
			}
			candidates = append(candidates, siblings[index])
		}
		return candidates, nil
	}
	for index := position - 1; index >= 0; index-- {
		if err := e.tick(); err != nil {
			return nil, err
		}
		candidates = append(candidates, siblings[index])
	}
	return candidates, nil
}

func relationMatch(match *matchSet, index int) truth {
	if match == nil {
		return selectorTrue
	}
	return match.values[index]
}

func addRelationValue(result *matchSet, inDomain []bool, index int, value truth) {
	if value == selectorFalse {
		return
	}
	if index >= 0 && index < len(inDomain) && inDomain[index] {
		result.values[index] = selectorOr(result.values[index], value)
		return
	}
	result.outside = selectorOr(result.outside, value)
}

func (e *evaluator) selectRelationIndex(result *matchSet, inDomain []bool, candidates []int, match *matchSet, index int) {
	if index < 0 {
		allowed := []int{}
		for _, candidate := range candidates {
			value := relationMatch(match, candidate)
			if value == selectorUnknown {
				for _, possible := range candidates {
					if relationMatch(match, possible) != selectorFalse {
						addRelationValue(result, inDomain, possible, selectorUnknown)
					}
				}
				return
			}
			if value == selectorTrue {
				allowed = append(allowed, candidate)
			}
		}
		target := index + len(allowed)
		if target >= 0 && target < len(allowed) {
			addRelationValue(result, inDomain, allowed[target], selectorTrue)
		}
		return
	}
	knownBefore, unknownBefore := 0, 0
	for _, candidate := range candidates {
		value := relationMatch(match, candidate)
		if value == selectorFalse {
			continue
		}
		low, high := knownBefore, knownBefore+unknownBefore
		if index < low {
			break
		}
		if index <= high {
			selected := selectorUnknown
			if value == selectorTrue && unknownBefore == 0 && index == knownBefore {
				selected = selectorTrue
			}
			addRelationValue(result, inDomain, candidate, selected)
		}
		if value == selectorTrue {
			knownBefore++
		} else {
			unknownBefore++
		}
	}
}

func (e *evaluator) evaluateRelation(expression *expressionNode, domain []int, complete bool) (matchSet, error) {
	result := e.blank()
	anchors, err := e.evaluate(expression.locator, domain, complete)
	if err != nil {
		return result, err
	}
	var match *matchSet
	if expression.match != nil {
		evaluated, err := e.evaluate(expression.match, e.allNodes(), complete)
		if err != nil {
			return result, err
		}
		match = &evaluated
	}
	result.outside = selectorOr(result.outside, anchors.outside)
	if !complete {
		result.outside = selectorOr(result.outside, e.unavailable("HIERARCHY_SCOPE_INCOMPLETE"))
	}
	inDomain := make([]bool, len(e.nodes))
	for _, index := range domain {
		inDomain[index] = true
	}
	for _, anchor := range domain {
		anchorTruth := anchors.values[anchor]
		if anchorTruth == selectorFalse {
			continue
		}
		candidates, err := e.axisCandidates(anchor, expression)
		if err != nil {
			return result, err
		}
		if !expression.hasIndex {
			for _, candidate := range candidates {
				value := selectorAnd(anchorTruth, relationMatch(match, candidate))
				addRelationValue(&result, inDomain, candidate, value)
			}
			continue
		}
		if anchorTruth == selectorUnknown {
			for _, candidate := range candidates {
				if relationMatch(match, candidate) != selectorFalse {
					addRelationValue(&result, inDomain, candidate, selectorUnknown)
				}
			}
			continue
		}
		e.selectRelationIndex(&result, inDomain, candidates, match, expression.index)
	}
	if expression.hasIndex && !complete {
		for index := range result.values {
			if result.values[index] == selectorTrue {
				result.values[index] = selectorUnknown
			}
		}
		if result.outside == selectorTrue {
			result.outside = selectorUnknown
		}
	}
	return result, nil
}

func (e *evaluator) evaluateChild(expression *expressionNode, domain []int, complete bool) (matchSet, error) {
	result := e.blank()
	all := e.allNodes()
	parents, err := e.evaluate(expression.parent, all, complete)
	if err != nil {
		return result, err
	}
	locators, err := e.evaluate(expression.locator, all, complete)
	if err != nil {
		return result, err
	}
	inDomain := make([]bool, len(e.nodes))
	for _, index := range domain {
		inDomain[index] = true
	}
	if !complete {
		e.unavailable("HIERARCHY_SCOPE_INCOMPLETE")
	}

	positions := make([]int, len(e.nodes))
	groupSizes := map[int]int{}
	if expression.hasIndex {
		for _, child := range all {
			if err := e.tick(); err != nil {
				return result, err
			}
			parent := e.parents[child]
			if parent < 0 || locators.values[child] == selectorFalse || parents.values[parent] == selectorFalse {
				positions[child] = -1
				continue
			}
			positions[child] = groupSizes[parent]
			groupSizes[parent]++
		}
	}

	for _, child := range all {
		if err := e.tick(); err != nil {
			return result, err
		}
		parent := e.parents[child]
		if parent < 0 {
			continue
		}
		value := selectorAnd(parents.values[parent], locators.values[child])
		if expression.hasIndex && value != selectorFalse {
			if value == selectorUnknown || positions[child] < 0 {
				value = selectorUnknown
			} else {
				target := expression.index
				if target < 0 {
					target += groupSizes[parent]
				}
				if target != positions[child] {
					value = selectorFalse
				}
			}
		}
		if value == selectorFalse {
			continue
		}
		if inDomain[child] {
			result.values[child] = value
		} else {
			result.outside = selectorOr(result.outside, value)
		}
	}
	if expression.hasIndex && !complete {
		for index := range result.values {
			if result.values[index] == selectorTrue {
				result.values[index] = selectorUnknown
			}
		}
		if result.outside == selectorTrue {
			result.outside = selectorUnknown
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
	case "ancestor", "sibling":
		relation, err := e.evaluateRelation(expression, domain, complete)
		if err != nil {
			return result, err
		}
		result = relation
	case "child":
		relation, err := e.evaluateChild(expression, domain, complete)
		if err != nil {
			return result, err
		}
		result = relation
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
			e.children = append(e.children, nil)
			if parent < 0 {
				e.roots = append(e.roots, index)
			} else {
				e.children[parent] = append(e.children[parent], index)
			}
			if err := flatten(node.Children, index, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err = flatten(observation.Tree, -1, 0); err != nil {
		return resolution, err
	}
	domain := e.allNodes()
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
