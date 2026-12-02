package android

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/providers"
)

func TestAndroidAppInstallGrantsRuntimePermissions(t *testing.T) {
	tests := []struct {
		name string
		got  []string
		want []string
	}{
		{
			name: "install",
			got:  androidAppInstallArgs("10", "/tmp/app.apk"),
			want: []string{"install", "-r", "--user", "10", "-g", "/tmp/app.apk"},
		},
		{
			name: "reset reinstall",
			got:  androidAppReinstallArgs("10", "/tmp/app.apk"),
			want: []string{"install", "--user", "10", "-g", "/tmp/app.apk"},
		},
		{
			name: "lifecycle app install",
			got:  append([]string{"-t", "transport-1"}, androidAppInstallArgs("10", "/tmp/app.apk")...),
			want: []string{"-t", "transport-1", "install", "-r", "--user", "10", "-g", "/tmp/app.apk"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !reflect.DeepEqual(tt.got, tt.want) {
				t.Fatalf("install args = %#v, want %#v", tt.got, tt.want)
			}
		})
	}
}

func TestAndroidPreparationHidesErrorDialogs(t *testing.T) {
	log := filepath.Join(t.TempDir(), "argv")
	tool := filepath.Join(t.TempDir(), "adb")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$VILOX_ARGV_LOG\"\n"
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VILOX_ARGV_LOG", log)
	provider := &Provider{PlatformProvider: &providers.PlatformProvider{Tool: tool}}
	transport := &lifecycleTransport{provider: provider, id: "transport-1"}
	if err := provider.hideAndroidErrorDialogs(context.Background(), transport); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	want := "-t\ntransport-1\nshell\n'settings' 'put' 'global' 'hide_error_dialogs' '1'\n"
	if string(raw) != want {
		t.Fatalf("hide-error-dialogs args = %q, want %q", raw, want)
	}
}
