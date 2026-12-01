package selector

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
)

// CaptureLayout describes geometry from one immutable native capture. It never
// infers hierarchy for flat producers or visibility from bounds alone.
type CaptureLayout struct {
	Viewport []int64
	Paths    map[string][]contracts.UINode
}

var ErrScrollSurfaceUnavailable = errors.New("COLLECT_CONTAINER_UNAVAILABLE")

type ScrollSurface struct {
	Bounds        []int64
	TargetBounds  []int64
	Signature     string
	TargetVisible bool
}

func Layout(observation contracts.Observation) (CaptureLayout, error) {
	layout := CaptureLayout{Paths: map[string][]contracts.UINode{}}
	raw, err := json.Marshal(observation.Viewport["physicalSize"])
	if err != nil || json.Unmarshal(raw, &layout.Viewport) != nil || len(layout.Viewport) != 2 || layout.Viewport[0] <= 0 || layout.Viewport[1] <= 0 {
		return layout, errors.New("LOCATOR_CAPTURE_GEOMETRY_REQUIRED")
	}
	layout.Viewport = []int64{0, 0, layout.Viewport[0], layout.Viewport[1]}
	var walk func([]contracts.UINode, []contracts.UINode) error
	walk = func(nodes []contracts.UINode, parents []contracts.UINode) error {
		if len(parents) > 64 {
			return errors.New("NATIVE_TREE_BUDGET")
		}
		for _, node := range nodes {
			if node.NodeID == "" || layout.Paths[node.NodeID] != nil || len(layout.Paths) >= 10000 {
				return errors.New("NATIVE_NODE_IDENTITY_INVALID")
			}
			if observation.TreeStructure == "flat" && len(node.Children) > 0 {
				return ErrHierarchyUnavailable
			}
			path := append(append([]contracts.UINode{}, parents...), node)
			layout.Paths[node.NodeID] = path
			if err := walk(node.Children, path); err != nil {
				return err
			}
		}
		return nil
	}
	if observation.TreeStructure != "flat" && observation.TreeStructure != "hierarchical" {
		return layout, errors.New("NATIVE_TREE_STRUCTURE_INVALID")
	}
	return layout, walk(observation.Tree, nil)
}
func ValidBounds(bounds []int64) bool {
	return len(bounds) == 4 && bounds[2] > bounds[0] && bounds[3] > bounds[1]
}
func Intersect(a, b []int64) []int64 {
	return []int64{max(a[0], b[0]), max(a[1], b[1]), min(a[2], b[2]), min(a[3], b[3])}
}
func (l CaptureLayout) Clip(node contracts.UINode) ([]int64, bool) {
	path := l.Paths[node.NodeID]
	box := append([]int64{}, l.Viewport...)
	if len(path) == 0 {
		return nil, false
	}
	for _, parent := range path {
		if !parent.Enabled || !ValidBounds(parent.Bounds) {
			return nil, false
		}
		box = Intersect(box, parent.Bounds)
		if !ValidBounds(box) {
			return nil, false
		}
	}
	return box, node.Visible != nil && *node.Visible
}
func CompleteResolve(observation contracts.Observation, query any) ([]contracts.UINode, error) {
	result, err := Resolve(observation, query)
	if err != nil {
		return nil, err
	}
	if !result.Complete {
		return nil, ErrFactsUnavailable
	}
	return result.Nodes, nil
}

// SurfaceSignature excludes capture-local IDs and changing text, but preserves
// actual geometry, hierarchy, native visibility, enabled state and identifiers.
func SurfaceSignature(observation contracts.Observation, roots, ancestors []contracts.UINode) (string, error) {
	if observation.KeyboardVisible == nil {
		return "", errors.New("KEYBOARD_STATE_UNAVAILABLE")
	}
	count := 0
	geometry := func(node contracts.UINode) ([]any, error) {
		count++
		if count > 10000 || node.NodeID == "" || len(node.Bounds) != 4 || node.Bounds[2] < node.Bounds[0] || node.Bounds[3] < node.Bounds[1] {
			return nil, errors.New("SCROLL_SURFACE_INVALID")
		}
		return []any{node.ID, node.Class, node.Package, node.Enabled, node.Visible, node.Bounds}, nil
	}
	var subtree func(contracts.UINode, int) ([]any, error)
	subtree = func(node contracts.UINode, depth int) ([]any, error) {
		if depth > 64 {
			return nil, errors.New("SCROLL_SURFACE_INVALID")
		}
		shape, err := geometry(node)
		if err != nil {
			return nil, err
		}
		children := []any{}
		for _, child := range node.Children {
			value, err := subtree(child, depth+1)
			if err != nil {
				return nil, err
			}
			children = append(children, value)
		}
		return []any{shape, children}, nil
	}
	layout, err := Layout(observation)
	if err != nil {
		return "", err
	}
	clip := layout.Viewport
	parents := []any{}
	trees := []any{}
	for _, parent := range ancestors {
		shape, err := geometry(parent)
		if err != nil {
			return "", err
		}
		parents = append(parents, shape)
		if !parent.Enabled || !ValidBounds(parent.Bounds) {
			return "", nil
		}
		clip = Intersect(clip, parent.Bounds)
	}
	var visible func(contracts.UINode, []int64) bool
	visible = func(node contracts.UINode, box []int64) bool {
		if !node.Enabled || !ValidBounds(node.Bounds) {
			return false
		}
		box = Intersect(box, node.Bounds)
		if !ValidBounds(box) {
			return false
		}
		if node.Visible != nil && *node.Visible {
			return true
		}
		for _, child := range node.Children {
			if visible(child, box) {
				return true
			}
		}
		return false
	}
	ready := false
	for _, root := range roots {
		value, err := subtree(root, 0)
		if err != nil {
			return "", err
		}
		trees = append(trees, value)
		ready = ready || visible(root, clip)
	}
	if !ready {
		return "", nil
	}
	raw, err := json.Marshal([]any{observation.TreeStructure, *observation.KeyboardVisible, parents, trees})
	return string(raw), err
}
func ContainerSurface(observation contracts.Observation, container contracts.UINode) (ScrollSurface, error) {
	layout, err := Layout(observation)
	if err != nil {
		return ScrollSurface{}, err
	}
	path := layout.Paths[container.NodeID]
	if len(path) == 0 {
		return ScrollSurface{}, ErrScrollSurfaceUnavailable
	}
	box := layout.Viewport
	for _, parent := range path {
		if !ValidBounds(parent.Bounds) {
			return ScrollSurface{}, ErrScrollSurfaceUnavailable
		}
		box = Intersect(box, parent.Bounds)
	}
	if !ValidBounds(box) {
		return ScrollSurface{}, ErrScrollSurfaceUnavailable
	}
	sig, err := SurfaceSignature(observation, []contracts.UINode{container}, path[:len(path)-1])
	return ScrollSurface{Bounds: box, Signature: sig}, err
}
