package android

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
	logPath := filepath.Join(dir, "adb.log")
	tool := filepath.Join(dir, "adb")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$VILOX_ADB_LOG"
case "$*" in
  *"'settings' 'get' 'secure' 'default_input_method'"*) printf '%s\n' 'com.example.previous/.PreviousIme' ;;
esac
`
	if err := os.WriteFile(tool, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VILOX_ADB_LOG", logPath)

	provider := New(tool, nil)
	device := contracts.Device{DeviceID: "device-1", Platform: "android", DebugTarget: "emulator-5554"}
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
		"-s emulator-5554 shell 'settings' 'get' 'secure' 'default_input_method'",
		"-s emulator-5554 shell 'ime' 'enable' 'dev.vilox.mobile/.ViloxIme'",
		"-s emulator-5554 shell 'ime' 'set' 'dev.vilox.mobile/.ViloxIme'",
		"-s emulator-5554 shell 'ime' 'set' 'com.example.previous/.PreviousIme'",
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
