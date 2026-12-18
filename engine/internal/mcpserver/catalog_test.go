package mcpserver

import (
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authz"
)

func TestAgentApproveIsHumanOnlyAndExcludedFromMCP(t *testing.T) {
	info, ok := contracts.Methods["agent.approve"]
	if !ok {
		t.Fatal("agent.approve missing from contract")
	}
	if !info.Human {
		t.Fatal("agent.approve must be human-only")
	}
	if info.MCP != "" || info.MCPPolicy != "" {
		t.Fatalf("agent.approve MCP metadata = %q/%q, want empty", info.MCP, info.MCPPolicy)
	}
	if info.CLI != "agent approve" {
		t.Fatalf("agent.approve CLI = %q, want %q", info.CLI, "agent approve")
	}
	if got := Resolve("vilox_agent", "approve"); got != "" {
		t.Fatalf("Resolve(vilox_agent, approve) = %q, want empty", got)
	}
	if err := authz.Operator().Require(info.Scope, "", info.Human); err != nil {
		t.Fatalf("operator require(human) = %v, want nil", err)
	}
	if err := authz.Client("mcp").Require(info.Scope, "", info.Human); err == nil || err.Error() != "HUMAN_REQUIRED" {
		t.Fatalf("mcp require(human) = %v, want HUMAN_REQUIRED", err)
	}
}

func TestAgentToolExcludesApproveButKeepsOtherActions(t *testing.T) {
	var actions []string
	found := false
	for _, raw := range Tools() {
		tool, _ := raw.(map[string]any)
		if tool["name"] != "vilox_agent" {
			continue
		}
		found = true
		schema, _ := tool["inputSchema"].(map[string]any)
		properties, _ := schema["properties"].(map[string]any)
		action, _ := properties["action"].(map[string]any)
		actions, _ = action["enum"].([]string)
	}
	if !found {
		t.Fatal("vilox_agent missing from MCP tools")
	}
	for _, action := range actions {
		if action == "approve" {
			t.Fatal("vilox_agent exposes approve")
		}
	}
	for _, method := range []string{"agent.create", "agent.get", "agent.message", "agent.step", "agent.cancel"} {
		action := Action("vilox_agent", method)
		if got := Resolve("vilox_agent", action); got != method {
			t.Fatalf("Resolve(vilox_agent, %q) = %q, want %q", action, got, method)
		}
	}
}
