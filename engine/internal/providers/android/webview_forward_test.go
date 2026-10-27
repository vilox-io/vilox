package android

import (
	"context"
	"dev.vilox/engine/internal/providers"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Command-boundary fixtures, not device acceptance. No live ADB server is used.
func TestWebViewForwardClosureAfterTransportReplacement(t *testing.T) {
	for _, mode := range []string{"absent", "present", "reassigned", "malformed", "unavailable"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			calls := filepath.Join(root, "calls")
			inventory := ""
			switch mode {
			case "present":
				inventory = testSerial + " tcp:60667 localabstract:webview_devtools_remote_10\n"
			case "reassigned":
				inventory = "another-device tcp:60667 localabstract:webview_devtools_remote_10\n"
			case "malformed":
				inventory = "incomplete inventory\n"
			}
			tool := androidFakeTool(t, "printf '%s\\n' \"$*\" >> "+shellWord(calls)+"\n"+
				"if [ \"$1\" = forward ] && [ \"$2\" = --list ]; then\n"+
				" [ "+shellWord(mode)+" != unavailable ] || exit 9\n"+
				" printf '%s' "+shellWord(inventory)+"\n exit 0\nfi\n"+
				// The original transport is gone. A new one must never receive
				// removal merely because it belongs to the same physical phone.
				"exit 11\n")
			a := &androidWebViewAdapter{provider: New(tool, providers.NewRegistry())}
			transport := &lifecycleTransport{provider: a.provider, id: "42", target: testSerial, identity: "android:" + testSerial}
			metadata := map[string]any{"debugTarget": testSerial, "local": "tcp:60667", "remote": "localabstract:webview_devtools_remote_10"}
			proof, err := a.closeForward(context.Background(), transport, metadata)
			if mode == "absent" {
				if err != nil || proof == "" {
					t.Fatal("complete host inventory did not prove the vanished forward", proof, err)
				}
			} else if err == nil || proof != "" {
				t.Fatal("unconfirmed or reassigned forward reported closed", proof, err)
			}
			raw, err := os.ReadFile(calls)
			if err != nil || strings.Contains(string(raw), "--remove") {
				t.Fatal("closure mutated an unconfirmed transport", string(raw), err)
			}
			if mode == "absent" && string(raw) != "forward --list\nforward --list\n" {
				t.Fatal("an absent host listener depended on a live phone", string(raw))
			}
		})
	}
}
