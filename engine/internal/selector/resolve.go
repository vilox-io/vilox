// Package selector projects a Vilox observation onto the device selector.
package selector

import (
	"fmt"
	"strings"

	"github.com/vilox-io/vilox-device/selector"
	"github.com/vilox-io/vilox/engine/contracts"
)

type Resolution = selector.Resolution

var (
	ErrHierarchyUnavailable = selector.ErrHierarchyUnavailable
	ErrFactsUnavailable     = selector.ErrFactsUnavailable
	Attribute               = selector.Attribute
	Canonicalize            = selector.Canonicalize
)

func Resolve(observation contracts.Observation, query any) (Resolution, error) {
	return selector.Resolve(selector.Tree{
		Tree: observation.Tree, TreeComplete: observation.TreeComplete, TreeStructure: observation.TreeStructure,
	}, query)
}

// Read consumers need a complete answer. Unknown native facts must not become
// an empty match set or a passing negative assertion. When the resolution is
// incomplete the evaluator's own reasons ride on the sentinel so callers keep
// errors.Is(ErrFactsUnavailable) while the operator sees why.
func ResolveComplete(observation contracts.Observation, selector any) ([]contracts.UINode, error) {
	resolved, err := Resolve(observation, selector)
	if err != nil {
		return nil, err
	}
	if !resolved.Complete {
		if len(resolved.UnavailableReasons) == 0 {
			return nil, ErrFactsUnavailable
		}
		return nil, fmt.Errorf("%w: %s", ErrFactsUnavailable, strings.Join(resolved.UnavailableReasons, ","))
	}
	return resolved.Nodes, nil
}
