// Package runanalysis derives decisions from collected and archived facts.
// It has no access to the workspace, device leases or the plugin runtime.
package runanalysis

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/redact"
)

// ProviderInput is the semantic part of a cell's binding. Source locations,
// catalog names and the order of declarations do not affect execution.
type ProviderInput struct {
	ID                                                            string
	Version                                                       int64
	Required                                                      bool
	Range                                                         string
	Plugin, Release, Artifact, Action, Model, Parameters, Problem string
	Missing                                                       bool
}

func Requirements(needs []contracts.CapabilityRequirement, platform string) []contracts.CapabilityRequirement {
	var relevant []contracts.CapabilityRequirement
	for _, need := range needs {
		if need.Platform == "" || need.Platform == platform {
			relevant = append(relevant, need)
		}
	}
	return relevant
}

// A mandatory OCR read and a conditional substring search in the same
// case require OCR at preflight, but require word boxes only on that branch.
func Providers(needs []contracts.CapabilityRequirement, snapshots []contracts.ProviderSnapshot) []ProviderInput {
	var inputs []ProviderInput
	for _, need := range needs {
		i := slices.IndexFunc(inputs, func(p ProviderInput) bool { return p.ID == need.ID && p.Version == need.Version })
		if i == -1 {
			i = len(inputs)
			inputs = append(inputs, ProviderInput{ID: need.ID, Version: need.Version, Missing: true})
		}
		p := &inputs[i]
		p.Required = p.Required || !need.Dynamic
		if need.MatchRange {
			if !need.Dynamic {
				p.Range = "required"
			} else if p.Range == "" {
				p.Range = "conditional"
			}
		}
	}
	slices.SortFunc(inputs, func(a, b ProviderInput) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Version, b.Version))
	})
	for i := range inputs {
		p := &inputs[i]
		for _, s := range snapshots {
			if s.ID != p.ID || s.Version != p.Version {
				continue
			}
			p.Plugin, p.Release, p.Artifact = s.PluginID, s.Entry.Version, s.Entry.PackageDigest
			p.Action, p.Model, p.Problem = s.Action, s.ModelDigest, s.Problem
			p.Missing = s.Problem == "" && (p.Plugin == "" || p.Action == "" || p.Artifact == "" || p.Release == "" || p.ID == "vision.ocr" && p.Model == "")
			if p.Range != "" && !s.MatchRange && p.Problem == "" {
				p.Problem = "PROVIDER_MATCH_RANGE_UNSUPPORTED"
			}
			if len(s.Parameters) > 0 {
				raw, err := json.Marshal(s.Parameters)
				if err != nil || redact.SensitiveValue(s.Parameters, nil) {
					p.Missing = true
				} else {
					p.Parameters = string(raw)
				}
			}
			break
		}
	}
	return inputs
}

func (p ProviderInput) Label() string {
	if p.Missing {
		return p.ID + " 无法判定"
	}
	parts := []string{p.ID}
	if p.Plugin != "" {
		parts = append(parts, p.Plugin+"@"+p.Release)
	}
	if p.Model != "" {
		parts = append(parts, "模型 "+p.Model[:min(12, len(p.Model))])
	}
	if p.Parameters != "" {
		parts = append(parts, redact.BoundString(p.Parameters, 160))
	}
	if p.Problem != "" {
		parts = append(parts, p.Problem)
	}
	return strings.Join(parts, " · ")
}

func (p ProviderInput) requirement() string {
	if p.ID == "" {
		return "none"
	}
	mode := "conditional"
	if p.Required {
		mode = "required"
	}
	return fmt.Sprintf("v%d %s", p.Version, mode)
}

// Differences is shared by preflight confirmation, impact and history.
// Missing evidence is its own dimension, never an inferred version change.
func Differences(before, after []ProviderInput) []contracts.InputDifference {
	var out []contracts.InputDifference
	compare := func(a, b ProviderInput) {
		id := cmp.Or(a.ID, b.ID)
		add := func(dimension, left, right string) {
			if left != right || dimension == "unverified" {
				out = append(out, contracts.InputDifference{CapabilityID: id, Dimension: dimension,
					Before: redact.BoundString(left, 160), After: redact.BoundString(right, 160), Conditional: !a.Required && !b.Required})
			}
		}
		if a.Missing || b.Missing {
			add("unverified", a.Label(), b.Label())
			return
		}
		add("requirement", a.requirement(), b.requirement())
		add("matchRange", a.Range, b.Range)
		add("provider", a.Plugin, b.Plugin)
		add("version", a.Release, b.Release)
		add("artifact", a.Artifact, b.Artifact)
		add("action", a.Action, b.Action)
		add("model", a.Model, b.Model)
		add("parameters", a.Parameters, b.Parameters)
		add("availability", a.Problem, b.Problem)
	}
	for _, old := range before {
		var next ProviderInput
		for _, p := range after {
			if p.ID == old.ID {
				next = p
				break
			}
		}
		compare(old, next)
	}
	for _, next := range after {
		if !slices.ContainsFunc(before, func(p ProviderInput) bool { return p.ID == next.ID }) {
			compare(ProviderInput{}, next)
		}
	}
	return out
}

func DescribeChanges(changes []contracts.InputDifference) string {
	names := map[string]string{
		"requirement": "能力要求", "matchRange": "词框要求", "provider": "提供者", "version": "版本",
		"artifact": "制品", "action": "动作", "model": "模型", "parameters": "参数", "availability": "可用性", "unverified": "证据",
	}
	parts := make([]string, 0, len(changes))
	for _, d := range changes {
		parts = append(parts, fmt.Sprintf("%s %s %s → %s", d.CapabilityID, names[d.Dimension], d.Before, d.After))
	}
	return strings.Join(parts, "，")
}
