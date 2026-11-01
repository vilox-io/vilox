package ios

import (
	"context"
	"debug/macho"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/providers"
)

func TestPreparationRequiresOnlyTheRunnerAndItsEmbeddedTest(t *testing.T) {
	for _, graph := range []string{"single-runner", "legacy-host", "detached-test"} {
		t.Run(graph, func(t *testing.T) {
			p, record, prep, _ := prepFixture(t)
			root := filepath.Dir(prep.Artifact)
			host := filepath.Join(root, "Debug-iphonesimulator", runnerAppName)
			test := "__TESTHOST__/PlugIns/ViloxAutomation.xctest"
			target := map[string]any{"TestHostPath": host, "TestBundlePath": test}
			switch graph {
			case "legacy-host":
				mobile := filepath.Join(root, "Debug-iphonesimulator", "ViloxMobile.app")
				writeBundle(t, mobile, "dev.vilox.mobile", "iPhoneSimulator", 7, macho.CpuArm64)
				target["UITargetAppPath"] = mobile
			case "detached-test":
				detached := filepath.Join(root, "ViloxAutomation.xctest")
				if err := os.Rename(filepath.Join(host, "PlugIns", "ViloxAutomation.xctest"), detached); err != nil {
					t.Fatal(err)
				}
				target["TestBundlePath"] = detached
			}
			// Use the second xctestrun format too: the provider must configure
			// the actual single target, independently of descriptor nesting.
			document := map[string]any{"TestConfigurations": []any{map[string]any{
				"TestTargets": []any{target},
			}}}
			bytes, err := json.Marshal(document)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(prep.Artifact, bytes, 0600); err != nil {
				t.Fatal(err)
			}
			_, err = p.PlanPreparation(context.Background(), record, prep)
			if graph == "single-runner" {
				if err != nil {
					t.Fatal("hostless Runner must remain preparable", err)
				}
			} else if err == nil {
				t.Fatal("invalid Runner graph reached preparation", graph)
			}
		})
	}
}

func TestRunnerConfigurationRejectsImplicitTargetAppOnPreparationAndReuse(t *testing.T) {
	for _, key := range []string{"UITargetAppPath", "UITargetAppBundleIdentifier"} {
		t.Run(key, func(t *testing.T) {
			descriptor, record, p := preparationProductFixture(t)
			raw, err := os.ReadFile(descriptor)
			if err != nil {
				t.Fatal(err)
			}
			var document map[string]any
			if err := json.Unmarshal(raw, &document); err != nil {
				t.Fatal(err)
			}
			document["Tests"].([]any)[0].(map[string]any)[key] = "dev.vilox.mobile"
			if err := configureTestRun(document, descriptor, "bootstrap"); err == nil || err.Error() != "IOS_RUNNER_TARGET_APP_NOT_ALLOWED" {
				t.Fatal("target App escaped single-Runner admission", err)
			}
			raw, _ = json.Marshal(document)
			if err := os.WriteFile(descriptor, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if match, err := p.PreparationArtifactsMatch(context.Background(), record, providers.Preparation{Artifact: descriptor}); match || err == nil {
				t.Fatal("reuse accepted a descriptor that reintroduced a target App", match, err)
			}
		})
	}
}
