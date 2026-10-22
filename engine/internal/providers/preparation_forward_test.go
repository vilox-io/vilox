package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreparationForwardRemovalNeedsActualReadBack(t *testing.T) {
	for _, platform := range []string{"android", "harmony"} {
		for _, mode := range []string{"removed", "still-present", "unreadable", "foreign"} {
			t.Run(platform+"/"+mode, func(t *testing.T) {
				root := t.TempDir()
				marker := filepath.Join(root, "removed")
				log := filepath.Join(root, "commands")
				tool := filepath.Join(root, "carrier")
				serial := "selected"
				if mode == "foreign" {
					serial = "neighbor"
				}
				row := serial + " tcp:55123 tcp:37192"
				if platform == "harmony" {
					row += " [Forward]"
				}
				body := "#!/bin/sh\nset -eu\nprintf '%s\\n' \"$*\" >> '" + log + "'\ncase \"$*\" in\n *--remove*|*' fport rm '*) touch '" + marker + "';;\n *) "
				if mode == "removed" {
					body += "[ ! -f '" + marker + "' ] || exit 0\n"
				}
				if mode == "unreadable" {
					body += "if [ -f '" + marker + "' ]; then printf '[Fail] inventory unavailable\\n'; exit 0; fi\n"
				}
				body += "printf '" + row + "\\n';;\nesac\n"
				if err := os.WriteFile(tool, []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
				p := PlatformProvider{Name: platform, Tool: tool}
				r := contracts.PreparationRecord{BindingProof: map[string]any{"debugTarget": "selected"}}
				proof, err := p.ClosePreparationForward(context.Background(), r, 55123, "tcp:37192")
				if (err == nil) != (mode == "removed") || mode == "removed" && proof == "" {
					t.Fatalf("ACK became closure proof: %q %v", proof, err)
				}
				calls, _ := os.ReadFile(log)
				if mode == "foreign" && (strings.Contains(string(calls), "--remove") || strings.Contains(string(calls), "fport rm")) {
					t.Fatal("removed neighbor mapping", string(calls))
				}
			})
		}
	}
}
