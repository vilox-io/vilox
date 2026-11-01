package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const grpcMockRoundtripSource = `import { test, op } from '@vilox/test';
test('gRPC error roundtrip', { requires: { 'rpc-error': 'network' }, network: { scope: 'rpc-errors' } }, async () => {
  await op('check.network', { obligationId: 'rpc-error', rule: 'rpc-error', timeoutMs: 1000 });
});
`

// This runs the real author save/freeze/export/collect path and resolves the
// frozen rules used by replay. Native execution and network wire acceptance
// belong to the separate provider and netplane integration checks.
func TestGRPCMockTerminalMetadataSurvivesSaveFreezeExportAndRecollect(t *testing.T) {
	for _, only := range []bool{false, true} {
		name := "separate terminal block"
		if only {
			name = "trailers only"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			o, _ := flowArchiveFixture(t)
			rule := map[string]any{
				"id": "rpc-error", "method": "POST", "host": "grpc-fixture.invalid", "path": "/fixture.Profile/Get",
				"action": "mock", "status": 200, "grpc": true, "grpcTrailersOnly": only,
				"headers": map[string]any{"content-type": []any{"application/grpc+proto"}},
				"trailers": map[string]any{
					"grpc-status": []any{"14"}, "grpc-message": []any{"service%20unavailable%25"},
					"grpc-status-details-bin": []any{"CA4="}, "x-repeat": []any{"first", "second"},
					"x-parts-bin": []any{"AQI=", "AwQ"},
				},
			}
			if !only {
				rule["bodyBase64"] = "AAAAAAA="
			}
			scopes := map[string]any{"rpc-errors": []any{rule}}
			draft, err := o.SaveDraft(ctx, "export-workspace", "", "gRPC error roundtrip", grpcMockRoundtripSource, "typescript", scopes, nil)
			if err != nil {
				t.Fatal(err)
			}
			caseID := draft["caseId"].(string)
			revision := draftRevision(t, o, "export-workspace", caseID)
			var saved map[string]any
			if _, err = o.Store.GetInWorkspace(ctx, "case_draft", caseID, "export-workspace", &saved); err != nil {
				t.Fatal(err)
			}
			assertSameJSON(t, saved["mockScopes"], scopes)
			version, err := o.Freeze(ctx, "export-workspace", caseID, "", revision, "")
			if err != nil {
				t.Fatal("freeze actual TypeScript with explicit gRPC terminal metadata", err)
			}
			var frozen workersup.Definition
			if _, err = o.Store.GetInWorkspace(ctx, "definition", version.DefinitionHash, "export-workspace", &frozen); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(frozen.SnapshotPath)
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := workersup.VerifySnapshot(raw)
			if err != nil {
				t.Fatal(err)
			}
			assertSameJSON(t, snapshot.Config["mockScopes"], scopes)
			assertSameJSON(t, frozen.Config["mockScopes"], scopes)
			wantRaw, err := json.Marshal(scopes["rpc-errors"])
			if err != nil {
				t.Fatal(err)
			}
			var want []netplane.Rule
			if err = json.Unmarshal(wantRaw, &want); err != nil {
				t.Fatal(err)
			}
			assertRules := func(def workersup.Definition) {
				t.Helper()
				if len(def.Manifest) != 1 || def.Manifest[0].Options.Network.Scope != "rpc-errors" {
					t.Fatal("named scope lost in author collection", def.Manifest)
				}
				resolved, err := networkRules(ctx, def, def.Manifest[0])
				if err != nil {
					t.Fatal("frozen scope did not resolve valid gRPC rules", err)
				}
				assertSameJSON(t, resolved, want)
				if len(resolved) != 1 || resolved[0].GrpcTrailersOnly == nil || *resolved[0].GrpcTrailersOnly != only {
					t.Fatal("explicit terminal shape lost", resolved)
				}
			}
			assertRules(frozen)
			exported, err := o.ExportDraft(ctx, "export-workspace", caseID, *revision)
			if err != nil {
				t.Fatal(err)
			}
			files := readFlowArchive(t, exported)
			var exportedScopes map[string]any
			if err = json.Unmarshal(files["mock-scopes.json"], &exportedScopes); err != nil {
				t.Fatal(err)
			}
			assertSameJSON(t, exportedScopes, scopes)
			project := flowArchiveProject(t, filepath.Dir(filepath.Dir(o.Workers.Bootstrap)))
			for name, body := range files {
				if err = os.WriteFile(filepath.Join(project, name), body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			config := "import {defineConfig} from '@vilox/test';\nimport mockScopes from './mock-scopes.json';\nexport default defineConfig({mockScopes});\n"
			if err = os.WriteFile(filepath.Join(project, "vilox.config.ts"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			recollected, err := o.Workers.Collect(ctx, "export-workspace", project, []string{"case.vilox.ts"}, nil)
			if err != nil {
				t.Fatal("collect exported real author code", err)
			}
			assertSameJSON(t, recollected.Config["mockScopes"], scopes)
			assertSameJSON(t, recollected.Manifest[0].Options, frozen.Manifest[0].Options)
			assertRules(recollected)
			// Updating the author draft must not mutate rules already bound to a
			// frozen case version, including its explicit false terminal shape.
			terminal := rule["trailers"].(map[string]any)
			terminal["grpc-status"] = []any{"7"}
			terminal["grpc-status-details-bin"] = []any{"CAc="}
			if _, err = o.SaveDraft(ctx, "export-workspace", caseID, "updated error", grpcMockRoundtripSource, "typescript", scopes, revision); err != nil {
				t.Fatal(err)
			}
			var unchanged workersup.Definition
			if _, err = o.Store.GetInWorkspace(ctx, "definition", version.DefinitionHash, "export-workspace", &unchanged); err != nil {
				t.Fatal(err)
			}
			assertRules(unchanged)
			if after, err := os.ReadFile(frozen.SnapshotPath); err != nil || string(after) != string(raw) {
				t.Fatal("author edit mutated the frozen snapshot", err)
			}
		})
	}
}
