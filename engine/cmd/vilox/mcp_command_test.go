package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPRuntimeIsNotInstalledByProtocolDiscovery(t *testing.T) {
	for _, workspace := range []string{"", "explicit-project"} {
		t.Run(workspace, func(t *testing.T) {
			missing := filepath.Join(t.TempDir(), "absent-payload")
			script := mcpMessage(1, "initialize", nil) + mcpMessage(2, "tools/list", nil) + mcpMessage(3, "resources/list", nil)
			var output bytes.Buffer
			if code := mcpCommand(strings.NewReader(script), &output, "unused-state", "unused-socket", workspace, []string{"--runtime", missing}); code != 0 {
				t.Fatal(code, output.String())
			}
			lines := strings.Split(strings.TrimSpace(output.String()), "\n")
			if len(lines) != 3 {
				t.Fatal(output.String())
			}
			for _, line := range lines {
				var response map[string]any
				if json.Unmarshal([]byte(line), &response) != nil || response["error"] != nil {
					t.Fatal("discovery required runtime/state access", line)
				}
			}
			// An actual read must surface the missing payload without falling
			// back to a different installation or starting an arbitrary Engine.
			output.Reset()
			script += mcpTool(4, "vilox_workspace_list", map[string]any{"params": map[string]any{}})
			if code := mcpCommand(strings.NewReader(script), &output, "unused-state", "unused-socket", workspace, []string{"--runtime", missing}); code != 0 || !strings.Contains(output.String(), missing) || !strings.Contains(output.String(), `"isError":true`) {
				t.Fatal(code, output.String())
			}
		})
	}
}

func TestMCPRejectsUnexpectedCommandArguments(t *testing.T) {
	for _, args := range [][]string{{"--runtime"}, {"extra"}, {"--runtime", "payload", "extra"}} {
		var output bytes.Buffer
		if code := mcpCommand(strings.NewReader(""), &output, "unused", "unused", "", args); code != 64 || output.Len() != 0 {
			t.Fatal(args, code, output.String())
		}
	}
}
