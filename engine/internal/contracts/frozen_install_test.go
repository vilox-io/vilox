package contracts

import (
	"strings"
	"testing"
)

func frozenInstallTarget(platform string, runtimes ...string) map[string]any {
	extension := map[string]string{"android": ".apk", "ios": ".ipa", "harmony": ".hap"}[platform]
	return map[string]any{"platform": platform, "runtimeKinds": runtimes, "sha256": strings.Repeat("a", 64), "extension": extension, "size": "42"}
}
func TestFrozenInstallTargetSelection(t *testing.T) {
	physical := frozenInstallTarget("ios", "physical")
	simulator := frozenInstallTarget("ios", "simulator")
	simulator["sha256"] = strings.Repeat("b", 64)
	config := map[string]any{"frozenInstallArtifacts": []any{physical, simulator}}
	for _, runtime := range []string{"physical", "simulator"} {
		selected, err := InstallArtifactFor(config, Device{Platform: "ios", Kind: runtime})
		if err != nil || selected == nil || selected["sha256"] != map[string]string{"physical": strings.Repeat("a", 64), "simulator": strings.Repeat("b", 64)}[runtime] {
			t.Fatal(runtime, selected, err)
		}
	}
	if _, err := InstallArtifactFor(config, Device{Platform: "ios", Kind: "unknown"}); err == nil || err.Error() != "INSTALL_TARGET_NOT_QUALIFIED" {
		t.Fatal("unknown runtime selected a platform-specific package", err)
	}
	if _, err := InstallArtifactFor(config, Device{Platform: "harmony", Kind: "physical"}); err == nil || err.Error() != "INSTALL_TARGET_NOT_QUALIFIED" {
		t.Fatal("unmatched platform skipped a declared target", err)
	}
	shared := map[string]any{"frozenInstallArtifacts": []any{frozenInstallTarget("android", "physical", "simulator")}}
	if selected, err := InstallArtifactFor(shared, Device{Platform: "android", Kind: "unknown"}); err != nil || selected == nil {
		t.Fatal("explicitly shared target rejected unknown runtime", selected, err)
	}
}
func TestFrozenInstallTargetRejectsAmbiguousAndMalformedMetadata(t *testing.T) {
	target := frozenInstallTarget("harmony", "physical", "simulator")
	for _, test := range []struct {
		name  string
		value any
		code  string
	}{
		{"ambiguous", []any{target, target}, "AMBIGUOUS_FROZEN_INSTALL_TARGET"},
		{"not-array", "bad", "INVALID_FROZEN_INSTALL_TARGET_SET"},
		{"missing-metadata", []any{map[string]any{"platform": "harmony"}}, "INVALID_FROZEN_INSTALL_ARTIFACT"},
		{"duplicate-runtime", []any{frozenInstallTarget("harmony", "physical", "physical")}, "INVALID_FROZEN_INSTALL_ARTIFACT"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := InstallArtifactFor(map[string]any{"frozenInstallArtifacts": test.value}, Device{Platform: "harmony", Kind: "physical"})
			if err == nil || err.Error() != test.code {
				t.Fatal(err)
			}
		})
	}
}
func TestFrozenInstallTargetOptionalDeclaration(t *testing.T) {
	for _, config := range []map[string]any{nil, {}, {"frozenInstallArtifacts": []any{}}} {
		selected, err := InstallArtifactFor(config, Device{Platform: "android", Kind: "physical"})
		if err != nil || selected != nil {
			t.Fatal(selected, err)
		}
	}
}
