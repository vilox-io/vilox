package harmony

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestExecutionSessionSwitchesToViloxIMEAndRestoresPrevious(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "hdc.log")
	tool := filepath.Join(dir, "hdc")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$VILOX_HDC_LOG"
case "$*" in
  *"'ime' '-g'"*) printf '%s\n' 'The current input method is: com.huawei.hmos.inputmethod, status: BASIC_MODE' ;;
esac
`
	if err := os.WriteFile(tool, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VILOX_HDC_LOG", logPath)

	provider := New(tool, nil)
	device := contracts.Device{DeviceID: "device-1", Platform: "harmony", DebugTarget: "127.0.0.1:5557"}
	ctx := context.Background()
	if err := provider.startSessionIME(ctx, device); err != nil {
		t.Fatal(err)
	}
	if err := provider.endSessionIME(ctx, device); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(raw)), "\n")
	want := []string{
		"-t 127.0.0.1:5557 shell 'ime' '-g'",
		"-t 127.0.0.1:5557 shell 'ime' '-e' 'dev.vilox.mobile'",
		"-t 127.0.0.1:5557 shell 'ime' '-s' 'dev.vilox.mobile'",
		"-t 127.0.0.1:5557 shell 'ime' '-s' 'com.huawei.hmos.inputmethod'",
	}
	if len(got) != len(want) {
		t.Fatalf("recorded %d commands, want %d:\n%s", len(got), len(want), raw)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("command %d = %q, want %q", index, got[index], want[index])
		}
	}
}
