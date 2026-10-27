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

// A scroll cannot reveal a known target clipped only along the other axis.
// A moving window must provide usable cross-axis geometry before admission.
// Missing or entirely empty target geometry does not establish an axis.
func (s ScrollSurface) AllowsScroll(direction string) bool {
	if len(s.TargetBounds) == 0 || s.TargetBounds[0] == s.TargetBounds[2] && s.TargetBounds[1] == s.TargetBounds[3] {
		return true
	}
	axis := 0
	if direction == "left" || direction == "right" {
		axis = 1
	}
	return min(s.Bounds[axis+2], s.TargetBounds[axis+2]) > max(s.Bounds[axis], s.TargetBounds[axis])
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

type scrollScope struct {
	kind     string
	query    any
	children []*scrollScope
}

func necessaryScrollScope(query any) (*scrollScope, bool) {
	object, _ := query.(map[string]any)
	kind, _ := object["kind"].(string)
	switch kind {
	case "filter", "nth":
		return necessaryScrollScope(object["locator"])
	case "descendant":
		inner, _ := necessaryScrollScope(object["locator"])
		ancestor := &scrollScope{kind: "ancestor", query: object["ancestor"]}
		if inner == nil {
			return ancestor, true
		}
		return &scrollScope{kind: "all", children: []*scrollScope{ancestor, inner}}, true
	case "and", "or":
		branches, _ := object["locators"].([]any)
		scopes := []*scrollScope{}
		constrained := false
		for _, branch := range branches {
			scope, bounded := necessaryScrollScope(branch)
			constrained = constrained || bounded
			if scope != nil {
				scopes = append(scopes, scope)
			}
		}
		if len(scopes) > 0 && (kind == "and" || len(scopes) == len(branches)) {
			scopeKind := "all"
			if kind == "or" {
				scopeKind = "any"
			}
			return &scrollScope{kind: scopeKind, children: scopes}, constrained
		}
		return nil, constrained
	}
	return nil, false
}
func ScrollTarget(observation contracts.Observation, query, container any) (ScrollSurface, error) {
	if err := Validate(query); err != nil {
		return ScrollSurface{}, err
	}
	layout, err := Layout(observation)
	if err != nil {
		return ScrollSurface{}, err
	}
	actual := query
	if container != nil {
		actual = map[string]any{"kind": "descendant", "ancestor": container, "locator": query}
	}
	targets, err := CompleteResolve(observation, actual)
	if err != nil {
		return ScrollSurface{}, err
	}
	if len(targets) > 1 {
		return ScrollSurface{}, errors.New("LOCATOR_AMBIGUOUS")
	}
	if container != nil {
		containers, err := CompleteResolve(observation, container)
		if err != nil {
			return ScrollSurface{}, err
		}
		if len(containers) > 1 {
			return ScrollSurface{}, errors.New("LOCATOR_SCOPE_AMBIGUOUS")
		}
		if len(containers) == 0 {
			return ScrollSurface{}, nil
		}
		surface, err := ContainerSurface(observation, containers[0])
		if errors.Is(err, ErrScrollSurfaceUnavailable) {
			return ScrollSurface{}, nil
		}
		if err != nil {
			return surface, err
		}
		if len(targets) == 1 {
			box, visible := layout.Clip(targets[0])
			surface.TargetVisible = visible && ValidBounds(Intersect(box, surface.Bounds))
			surface.TargetBounds = targets[0].Bounds
		}
		return surface, nil
	}
	if len(targets) == 1 {
		if _, visible := layout.Clip(targets[0]); visible {
			sig, err := SurfaceSignature(observation, observation.Tree, nil)
			return ScrollSurface{Bounds: layout.Viewport, Signature: sig, TargetVisible: true}, err
		}
	}
	scope, constrained := necessaryScrollScope(query)
	if constrained && scope == nil {
		return ScrollSurface{}, errors.New("LOCATOR_SCROLL_CONTAINER_AMBIGUOUS")
	}
	roots := map[*scrollScope]map[string]bool{}
	var resolveScope func(*scrollScope) error
	resolveScope = func(scope *scrollScope) error {
		if scope == nil {
			return nil
		}
		if scope.kind == "ancestor" {
			nodes, err := CompleteResolve(observation, scope.query)
			if err != nil {
				return err
			}
			roots[scope] = map[string]bool{}
			for _, node := range nodes {
				roots[scope][node.NodeID] = true
			}
		}
		for _, child := range scope.children {
			if err := resolveScope(child); err != nil {
				return err
			}
		}
		return nil
	}
	if err := resolveScope(scope); err != nil {
		return ScrollSurface{}, err
	}
	var within func(*scrollScope, []contracts.UINode) bool
	within = func(scope *scrollScope, path []contracts.UINode) bool {
		if scope == nil {
			return true
		}
		if scope.kind == "ancestor" {
			for _, node := range path {
				if roots[scope][node.NodeID] {
					return true
				}
			}
			return false
		}
		for _, child := range scope.children {
			ok := within(child, path)
			if scope.kind == "all" && !ok {
				return false
			}
			if scope.kind == "any" && ok {
				return true
			}
		}
		return scope.kind == "all"
	}
	candidates := []contracts.UINode{}
	if len(targets) == 1 && observation.TreeStructure == "hierarchical" {
		path := layout.Paths[targets[0].NodeID]
		for i := len(path) - 2; i >= 0; i-- {
			node := path[i]
			if node.Scrollable != nil && *node.Scrollable && within(scope, path[:i+1]) {
				candidates = append(candidates, node)
			}
		}
	} else {
		var walk func([]contracts.UINode)
		walk = func(nodes []contracts.UINode) {
			for _, node := range nodes {
				if node.Scrollable != nil && *node.Scrollable && within(scope, layout.Paths[node.NodeID]) {
					candidates = append(candidates, node)
				}
				walk(node.Children)
			}
		}
		walk(observation.Tree)
	}
	var surfaces []ScrollSurface
	var surfaceNodes []string
	for _, node := range candidates {
		surface, err := ContainerSurface(observation, node)
		if errors.Is(err, ErrScrollSurfaceUnavailable) {
			continue
		}
		if err != nil {
			return ScrollSurface{}, err
		}
		if surface.Signature == "" {
			continue
		}
		surfaces = append(surfaces, surface)
		surfaceNodes = append(surfaceNodes, node.NodeID)
		if len(targets) == 1 && observation.TreeStructure == "hierarchical" {
			break
		}
	}
	outer := []ScrollSurface{}
	ready := map[string]bool{}
	for _, id := range surfaceNodes {
		ready[id] = true
	}
	for index, surface := range surfaces {
		nested := false
		if observation.TreeStructure == "hierarchical" {
			path := layout.Paths[surfaceNodes[index]]
			for _, parent := range path[:len(path)-1] {
				nested = nested || ready[parent.NodeID]
			}
		}
		if !nested {
			outer = append(outer, surface)
		}
	}
	if len(outer) > 1 {
		return ScrollSurface{}, errors.New("LOCATOR_SCROLL_CONTAINER_AMBIGUOUS")
	}
	if len(outer) == 1 {
		if len(targets) == 1 {
			outer[0].TargetBounds = targets[0].Bounds
		}
		return outer[0], nil
	}
	return ScrollSurface{}, nil
}
