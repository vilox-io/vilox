package evidence

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestDynamicMockArchiveRejectsChangedForeignOrUnboundOriginalAssets(t *testing.T) {
	for _, mode := range []string{"missing-snapshot", "foreign-snapshot", "changed-snapshot", "missing-application", "foreign-application", "changed-rules", "application-hash", "snapshot-hash", "binding-owner", "unsafe-version", "unsafe-application", "unsealed-copy", "empty-effective"} {
		t.Run(mode, func(t *testing.T) {
			s, _ := evidenceFixture(t)
			ctx := context.Background()
			baseRules := []contracts.NetworkRule{}
			appRules := []contracts.NetworkRule{{ID: "rule", Action: "mock", Status: 200, Body: "exact-original"}}
			rawBase, _ := json.Marshal(baseRules)
			rawApp, _ := json.Marshal(appRules)
			snapshot := contracts.NetworkRuleSnapshot{Version: "version_original", BindingID: "binding", AttemptID: "attempt", BaseRevision: "base_revision", Applications: []string{"mock_original"}, RulesHash: contentHash(rawApp), CreatedAt: store.Now()}
			if mode == "empty-effective" {
				snapshot.Applications = []string{}
				snapshot.RulesHash = contentHash([]byte("null"))
			}
			if mode == "unsafe-version" {
				snapshot.Version = "../other"
			}
			if mode == "unsafe-application" {
				snapshot.Applications = []string{"../other"}
			}
			if mode == "snapshot-hash" {
				snapshot.RulesHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			}
			binding := contracts.Binding{BindingID: "binding", OwnerScope: "run", OwnerID: "run", AttemptID: "attempt", RuleRevision: "base_revision", ScopeHash: contentHash(rawBase)}
			if mode == "binding-owner" {
				binding.OwnerID = "other-run"
			}
			application := archivedDynamicApplication{MockID: "mock_original", BindingID: "binding", AttemptID: "attempt", RuleRevision: "app_revision", RulesHash: contentHash(rawApp)}
			if mode == "application-hash" {
				application.RulesHash = "different"
			}
			base := archivedDynamicRevision{Revision: "base_revision", WorkspaceID: "w", RulesHash: contentHash(rawBase), Rules: baseRules}
			revision := archivedDynamicRevision{Revision: "app_revision", WorkspaceID: "w", RulesHash: contentHash(rawApp), Rules: appRules}
			if mode == "changed-rules" {
				revision.Rules[0].Body = "rewritten"
			}
			for _, doc := range []store.Doc{{Kind: "network_rule_revision", ID: base.Revision, Workspace: "w", Value: base}, {Kind: "network_rule_revision", ID: revision.Revision, Workspace: "w", Value: revision}, {Kind: "binding", ID: binding.BindingID, Workspace: "w", Value: binding}} {
				if err := s.DB.Put(ctx, doc.Kind, doc.ID, doc.Workspace, doc.Value); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "missing-snapshot" {
				scope := "w"
				if mode == "foreign-snapshot" {
					scope = "other"
				}
				stored := snapshot
				if mode == "changed-snapshot" {
					stored.CreatedAt = "changed"
				}
				if err := s.DB.Put(ctx, "network_attempt_rule_snapshot", snapshot.Version, scope, stored); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "missing-application" {
				scope := "w"
				if mode == "foreign-application" {
					scope = "other"
				}
				if err := s.DB.Put(ctx, "network_rule_application", application.MockID, scope, application); err != nil {
					t.Fatal(err)
				}
			}
			payload, _ := json.Marshal(map[string]any{"networkRuleSnapshots": []contracts.NetworkRuleSnapshot{snapshot}, "networkRuleRevisions": []string{base.Revision, revision.Revision}})
			report := map[string]any{"manifestHash": contentHash(payload), "sealedPayloadBase64": base64.StdEncoding.EncodeToString(payload), "networkRuleSnapshots": false}
			archive, err := s.ExportDownload(ctx, "w", "run", "reader", report)
			if mode == "unsealed-copy" || mode == "empty-effective" {
				if err != nil || archive.Sha256 == "" {
					t.Fatal("mutable envelope overrode sealed history", archive, err)
				}
				return
			}
			if err == nil {
				t.Fatal("invalid dynamic history exported", mode)
			}
			records, err := s.DB.List(ctx, "report_archive", "w")
			if err != nil || len(records) != 0 {
				t.Fatal("failed archive leaked reservation", records, err)
			}
		})
	}
}
