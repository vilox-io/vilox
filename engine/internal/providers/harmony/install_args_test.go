package harmony

import (
	"reflect"
	"testing"
)

func TestHarmonyInstallGrantArguments(t *testing.T) {
	tests := []struct {
		name string
		got  []string
		want []string
	}{
		{
			name: "test app install",
			got:  harmonyInstallArgs("device-1", "/tmp/app.hap"),
			want: []string{"-t", "device-1", "install", "-r", "-g", "/tmp/app.hap"},
		},
		{
			name: "executor preparation install",
			got:  harmonyInstallArgsFor("device-1", "/tmp/executor.hap", false),
			want: []string{"-t", "device-1", "install", "-r", "/tmp/executor.hap"},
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
