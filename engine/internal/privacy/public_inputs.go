package privacy

import (
	"bytes"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"unicode"
)

type publicInputPolicy struct {
	Platform string   `json:"platform"`
	App      string   `json:"app"`
	IDs      []string `json:"ids"`
}

func publicInputsField(value any, w contracts.Workspace) ([]publicInputPolicy, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, errors.New("PRIVACY_PUBLIC_INPUTS_INVALID")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var declarations []publicInputPolicy
	if decoder.Decode(&declarations) != nil || declarations == nil || len(declarations) > 32 {
		return nil, errors.New("PRIVACY_PUBLIC_INPUTS_INVALID")
	}
	groups, count := map[string]bool{}, 0
	for i := range declarations {
		declaration := &declarations[i]
		// UiTest currently lacks a protected-input accessor. This explicit
		// exception applies only to its unknown inputs, not other runtimes.
		if declaration.Platform != "harmony" || declaration.App == "" || len(declaration.IDs) == 0 || len(declaration.IDs) > 64 {
			return nil, errors.New("PRIVACY_PUBLIC_INPUTS_INVALID")
		}
		inScope := w.Apps[declaration.Platform] == declaration.App
		for _, app := range w.AllowedApps[declaration.Platform] {
			inScope = inScope || app == declaration.App
		}
		if !inScope || groups[declaration.App] {
			return nil, errors.New("PRIVACY_PUBLIC_INPUTS_APP_SCOPE_INVALID")
		}
		groups[declaration.App] = true
		seen := map[string]bool{}
		for _, id := range declaration.IDs {
			count++
			if count > 256 || id == "" || len(id) > 256 || strings.TrimSpace(id) != id || strings.ContainsAny(id, "*?") || strings.IndexFunc(id, unicode.IsControl) >= 0 || seen[id] {
				return nil, errors.New("PRIVACY_PUBLIC_INPUTS_ID_INVALID")
			}
			seen[id] = true
		}
		sort.Strings(declaration.IDs)
	}
	sort.Slice(declarations, func(i, j int) bool { return declarations[i].App < declarations[j].App })
	return declarations, nil
}

func (c *Context) declaredPublicInput(platform, app, id string) bool {
	if platform != "harmony" || app == "" || id == "" {
		return false
	}
	for _, declaration := range c.publicInputs {
		if declaration.Platform == platform && declaration.App == app {
			for _, declared := range declaration.IDs {
				if declared == id {
					return true
				}
			}
		}
	}
	return false
}

// classifyPublicInputs is applied to both raw frames before deriving either
// screenshot masks or the retained tree. Unique, matching identities in both
// frames are required; a protected/secret/explicitly sensitive sample wins.
func (c *Context) classifyPublicInputs(first, second []contracts.UINode, platform, app string) {
	type inputIdentity struct {
		count    int
		class    string
		eligible bool
	}
	index := func(nodes []contracts.UINode) map[string]inputIdentity {
		result := map[string]inputIdentity{}
		var walk func([]contracts.UINode)
		walk = func(nodes []contracts.UINode) {
			for _, node := range nodes {
				if node.ID != "" {
					entry := result[node.ID]
					entry.count++
					entry.class = node.Class
					entry.eligible = node.InputProtection == "unknown" && node.Package == app && c.declaredPublicInput(platform, app, node.ID) && !c.HasSecret(node.Text) && !c.HasSecret(node.ID)
					for _, selector := range c.sensitive {
						if matchNode(node, selector) {
							entry.eligible = false
						}
					}
					result[node.ID] = entry
				}
				walk(node.Children)
			}
		}
		walk(nodes)
		return result
	}
	a, b := index(first), index(second)
	public := map[string]bool{}
	for id, left := range a {
		right := b[id]
		if left.count == 1 && right.count == 1 && left.eligible && right.eligible && left.class == right.class {
			public[id] = true
		}
	}
	var mark func([]contracts.UINode)
	mark = func(nodes []contracts.UINode) {
		for i := range nodes {
			node := &nodes[i]
			switch node.InputProtection {
			case "protected":
				node.Sensitive = true
			case "unknown":
				node.Sensitive = true
				if public[node.ID] {
					node.Sensitive, node.InputProtection = false, "public"
				}
			case "public":
				// Harmony's raw UiTest producer cannot prove this state. The
				// public classification is produced here from current policy.
				if platform == "harmony" {
					node.Sensitive, node.InputProtection = true, "unknown"
				}
			}
			mark(node.Children)
		}
	}
	mark(first)
	mark(second)
}
