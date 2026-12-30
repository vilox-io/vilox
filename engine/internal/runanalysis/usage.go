package runanalysis

import (
	"fmt"
	"slices"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

// Executed reads step receipts, never the current plugin installation.
// A complete trace can prove that an optional branch was not entered.
func Executed(needs []contracts.CapabilityRequirement, snapshots []contracts.ProviderSnapshot, steps []rundir.Step) ([]ProviderInput, string) {
	used := map[string]bool{}
	for i, step := range steps {
		if step.Index != i+1 || step.EvidenceError != "" {
			return nil, "步骤或证据不完整"
		}
		if step.Action != "capability.call" {
			continue
		}
		facts, _ := step.Facts["capability"].(map[string]any)
		id, _ := facts["id"].(string)
		if id == "" || !slices.ContainsFunc(needs, func(n contracts.CapabilityRequirement) bool { return n.ID == id }) {
			return nil, "能力调用缺少对应的收集记录"
		}
		var verified bool
		for _, p := range snapshots {
			if id != p.ID {
				continue
			}
			verified = p.Problem == "" && facts["pluginId"] == p.PluginID && facts["packageDigest"] == p.Entry.PackageDigest &&
				(p.ModelDigest == "" || facts["modelDigest"] == p.ModelDigest)
			break
		}
		if !verified {
			return nil, fmt.Sprintf("%s 调用与冻结的插件或模型不符，或缺少回执", id)
		}
		match, _ := facts["matchRange"].(bool)
		used[id] = used[id] || match
	}
	var active []contracts.CapabilityRequirement
	for _, need := range needs {
		match, called := used[need.ID]
		if need.Dynamic && (!called || need.MatchRange && !match) {
			continue
		}
		active = append(active, need)
	}
	inputs := Providers(active, snapshots)
	for _, p := range inputs {
		if p.Missing || p.Problem != "" {
			return inputs, p.Label()
		}
	}
	return inputs, ""
}

func ProviderLabels(inputs []ProviderInput) []string {
	var labels []string
	for _, p := range inputs {
		labels = append(labels, p.Label())
	}
	return labels
}
