package runanalysis

import (
	"fmt"
	"slices"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

// Executed reads step receipts, never the current plugin installation.
// Even a mandatory declaration can describe a locator that was never resolved.
func Executed(needs []contracts.CapabilityRequirement, snapshots []contracts.ProviderSnapshot, steps []rundir.Step) ([]ProviderInput, string) {
	if len(steps) == 0 {
		return nil, "缺少步骤回执"
	}
	used := map[string]bool{}
	for i, step := range steps {
		if step.Index != i+1 || step.Action == "" || step.EvidenceError != "" {
			return nil, "步骤或证据不完整"
		}
		if step.Action != "capability.call" {
			continue
		}
		facts, _ := step.Facts["capability"].(map[string]any)
		id, _ := facts["id"].(string)
		version, hasVersion := contracts.JSONInteger(facts["version"])
		match, hasMatch := facts["matchRange"].(bool)
		if id == "" || !hasVersion || !hasMatch {
			return nil, fmt.Sprintf("第 %d 步能力回执缺少有效的 id、version 或 matchRange", step.Index)
		}
		if !slices.ContainsFunc(needs, func(n contracts.CapabilityRequirement) bool {
			return n.ID == id && n.Version == version && (!match || n.MatchRange)
		}) {
			return nil, fmt.Sprintf("第 %d 步调用的能力、版本或词框要求与收集声明不符", step.Index)
		}
		idx := slices.IndexFunc(snapshots, func(p contracts.ProviderSnapshot) bool {
			return p.ID == id && p.Version == version
		})
		if idx < 0 {
			return nil, fmt.Sprintf("%s v%d 缺少冻结的提供者", id, version)
		}
		p := snapshots[idx]
		if facts["pluginId"] != p.PluginID || facts["packageDigest"] != p.Entry.PackageDigest || facts["modelDigest"] != p.ModelDigest {
			return nil, fmt.Sprintf("第 %d 步 %s 的插件、制品或模型回执与冻结绑定不符", step.Index, id)
		}
		used[id] = used[id] || match
	}
	var active []contracts.CapabilityRequirement
	for _, need := range needs {
		match, called := used[need.ID]
		if !called {
			continue
		}
		need.MatchRange = need.MatchRange && match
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
