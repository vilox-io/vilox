package orchestrator

import (
	"strings"
	"testing"
)

func TestPluginVersionCompatibleBoundRange(t *testing.T) {
	if err := pluginVersionCompatible("0.1.1", ">=0.1.1 <1.0.0"); err != nil {
		t.Fatalf("bound 0.1.1 rejected compatible range: %v", err)
	}
	err := pluginVersionCompatible("0.1.1", ">=0.2.0 <1.0.0")
	if err == nil || !strings.Contains(err.Error(), "PLUGIN_BINDING_VERSION_MISMATCH") {
		t.Fatalf("bound 0.1.1 accepted higher range, err=%v", err)
	}
}

func TestDecodePluginVersionUsesBoundVersion(t *testing.T) {
	version, err := decodePluginVersion("0.1.1", ">=0.1.1 <1.0.0")
	if err != nil {
		t.Fatalf("compatible range: %v", err)
	}
	if version != "0.1.1" {
		t.Fatalf("decode version = %q, want bound 0.1.1", version)
	}
	if _, err := decodePluginVersion("0.1.1", ">=0.2.0 <1.0.0"); err == nil {
		t.Fatal("incompatible range produced a decode version")
	}
}
