// Package selector projects a Vilox observation onto the device selector.
package selector

import (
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
