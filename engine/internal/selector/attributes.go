package selector

import "sort"

// Attributes describes the native facts an expression may inspect. It walks
// the compiled AST, including negative/existential branches; no short-circuit
// or missing current match can erase a future branch's read requirements.
func Attributes(value any) ([]string, error) {
	expression, err := (&parser{}).parse(value, 1)
	if err != nil {
		return nil, err
	}
	fields := map[string]bool{}
	var visit func(*expressionNode)
	visit = func(node *expressionNode) {
		if node == nil {
			return
		}
		for _, predicate := range node.predicates {
			fields[predicate.field] = true
		}
		if node.hasText != nil || node.hasNotText != nil {
			fields["text"] = true
		}
		for _, child := range node.children {
			visit(child)
		}
		visit(node.ancestor)
		visit(node.locator)
		visit(node.has)
		visit(node.hasNot)
	}
	visit(expression)
	result := make([]string, 0, len(fields))
	for field := range fields {
		result = append(result, field)
	}
	sort.Strings(result)
	return result, nil
}
