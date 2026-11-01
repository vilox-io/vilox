package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPRuntimeIsNotInstalledByProtocolDiscovery(t *testing.T) {
	for _, workspace := range []string{"", "explicit-project"} {
		t.Run(workspace, func(t *testing.T) {
			missing := filepath.Join(t.TempDir(), "absent-payload")
			script := mcpMessage(1, "initialize", nil) + mcpMessage(2, "tools/list", nil) + mcpMessage(3, "resources/list", nil)
			code, output := mcpTranscript(t, script, func(_ context.Context, input io.Reader, output io.Writer) int {
				return mcpCommand(input, output, "unused-state", "unused-socket", workspace, []string{"--runtime", missing})
			})
			if code != 0 {
				t.Fatal(code, output)
			}
			lines := strings.Split(strings.TrimSpace(output), "\n")
			if len(lines) != 3 {
				t.Fatal(output)
			}
			for _, line := range lines {
				var response map[string]any
				if json.Unmarshal([]byte(line), &response) != nil || response["error"] != nil {
					t.Fatal("discovery required runtime/state access", line)
				}
			}
			// An actual read must surface the missing payload without falling
			// back to a different installation or starting an arbitrary Engine.
			script += mcpTool(4, "workspace.list", map[string]any{"params": map[string]any{}})
			code, output = mcpTranscript(t, script, func(_ context.Context, input io.Reader, output io.Writer) int {
				return mcpCommand(input, output, "unused-state", "unused-socket", workspace, []string{"--runtime", missing})
			})
			if code != 0 || !strings.Contains(output, missing) || !strings.Contains(output, `"isError":true`) {
				t.Fatal(code, output)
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
