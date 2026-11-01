package evidence

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestDynamicMockArchiveRejectsChangedForeignOrUnboundOriginalAssets(t *testing.T) {
	for _, test := range []struct {
		mode, want string
		success    bool
	}{
		{mode: "missing-snapshot"},
		{mode: "foreign-snapshot"},
		{mode: "changed-snapshot", want: "REPORT_NETWORK_SNAPSHOT_CHANGED"},
		{mode: "missing-application"},
		{mode: "foreign-application"},
		{mode: "changed-rules", want: "REPORT_NETWORK_RULE_IDENTITY_INVALID"},
		{mode: "application-hash", want: "REPORT_NETWORK_RULE_IDENTITY_INVALID"},
		{mode: "snapshot-hash", want: "REPORT_NETWORK_SNAPSHOT_HASH_MISMATCH"},
		{mode: "binding-owner", want: "REPORT_NETWORK_BINDING_IDENTITY_INVALID"},
		{mode: "unsafe-version", want: "REPORT_NETWORK_SNAPSHOT_INVALID"},
		{mode: "unsafe-application", want: "REPORT_NETWORK_RULE_REFERENCE_INVALID"},
		{mode: "unsealed-copy", success: true},
		{mode: "empty-effective", success: true},
		{mode: "changed-live-binding", success: true},
		{mode: "no-dynamic-snapshot", success: true},
		{mode: "missing-binding-receipt", want: "REPORT_NETWORK_BINDING_RECEIPTS_REQUIRED"},
		{mode: "binding-receipt-hash", want: "REPORT_NETWORK_BINDING_HASH_MISMATCH"},
		{mode: "binding-receipt-base64", want: "REPORT_NETWORK_BINDING_HASH_MISMATCH"},
		{mode: "binding-receipt-id", want: "REPORT_NETWORK_BINDING_SELECTION_INVALID"},
		{mode: "binding-receipt-attempt", want: "REPORT_NETWORK_BINDING_SELECTION_INVALID"},
		{mode: "duplicate-binding", want: "REPORT_NETWORK_BINDING_RECEIPTS_REQUIRED"},
		{mode: "unsafe-binding", want: "REPORT_NETWORK_BINDING_RECEIPT_INVALID"},
		{mode: "unselected-binding", want: "REPORT_NETWORK_BINDING_RECEIPTS_REQUIRED"},
		{mode: "binding-environment", want: "REPORT_NETWORK_BINDING_SCOPE_MISMATCH"},
		{mode: "binding-raw-unknown", want: "REPORT_NETWORK_BINDING_IDENTITY_INVALID"},
		{mode: "binding-null-environment", want: "REPORT_NETWORK_BINDING_IDENTITY_INVALID"},
	} {
		mode := test.mode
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
			environment := &contracts.NetworkEnvironment{HostsOverrides: map[string]string{"fixture.invalid": "127.0.0.1"}, RequestHeaderOverrides: map[string][]string{"X-Environment": {"frozen"}}}
			binding := contracts.Binding{BindingID: "binding", OwnerScope: "run", OwnerID: "run", AttemptID: "attempt", RuleRevision: "base_revision", ScopeHash: contracts.NetworkBindingScopeHash(contentHash(rawBase), environment), State: "sealed", SessionID: "session", Environment: environment}
			if mode == "binding-owner" {
				binding.OwnerID = "other-run"
			}
			if mode == "binding-environment" {
				binding.Environment.HostsOverrides["fixture.invalid"] = "127.0.0.2"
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
			original, err := json.Marshal(binding)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "binding-raw-unknown" || mode == "binding-null-environment" {
				var modified map[string]any
				if err := json.Unmarshal(original, &modified); err != nil {
					t.Fatal(err)
				}
				if mode == "binding-raw-unknown" {
					modified["unknown"] = true
				} else {
					modified["environment"] = nil
				}
				original, err = json.Marshal(modified)
				if err != nil {
					t.Fatal(err)
				}
			}
			receipt := contracts.NetworkBindingSnapshot{BindingID: binding.BindingID, AttemptID: binding.AttemptID, Sha256: contentHash(original), BodyBase64: base64.StdEncoding.EncodeToString(original)}
			switch mode {
			case "binding-receipt-hash":
				receipt.Sha256 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			case "binding-receipt-base64":
				receipt.BodyBase64 = "!bad-base64!"
			case "binding-receipt-id":
				receipt.BindingID = "other-binding"
			case "binding-receipt-attempt":
				receipt.AttemptID = "other-attempt"
			case "unsafe-binding":
				receipt.BindingID = "../other-binding"
			}
			selected := contracts.Attempt{AttemptID: "attempt", RunID: "run", BindingID: binding.BindingID}
			if mode == "unselected-binding" {
				selected.BindingID = ""
			}
			bindings := []contracts.NetworkBindingSnapshot{receipt}
			if mode == "duplicate-binding" {
				bindings = append(bindings, receipt)
			}
			snapshots := []contracts.NetworkRuleSnapshot{snapshot}
			if mode == "no-dynamic-snapshot" {
				snapshots = []contracts.NetworkRuleSnapshot{}
			}
			sealed := map[string]any{"attempts": []contracts.Attempt{selected}, "networkBindingSnapshots": bindings, "networkRuleSnapshots": snapshots, "networkRuleRevisions": []string{base.Revision, revision.Revision}}
			if mode == "missing-binding-receipt" {
				delete(sealed, "networkBindingSnapshots")
			}
			payload, err := json.Marshal(sealed)
			if err != nil {
				t.Fatal(err)
			}
			report := map[string]any{"manifestHash": contentHash(payload), "sealedPayloadBase64": base64.StdEncoding.EncodeToString(payload), "networkRuleSnapshots": false, "networkBindingSnapshots": false}
			if mode == "changed-live-binding" {
				binding.OwnerID = "later-owner"
				binding.Environment = &contracts.NetworkEnvironment{}
				if err := s.DB.Put(ctx, "binding", binding.BindingID, "w", binding); err != nil {
					t.Fatal(err)
				}
			}
			archive, err := s.ExportDownload(ctx, "w", "run", "reader", report)
			if test.success {
				if err != nil || archive.Sha256 == "" {
					t.Fatal("mutable envelope overrode sealed history", archive, err)
				}
				return
			}
			if err == nil {
				t.Fatal("invalid dynamic history exported", mode)
			}
			if test.want != "" && err.Error() != test.want {
				t.Fatalf("wrong failure boundary: got %v, want %s", err, test.want)
			}
			if test.want == "" && !errors.Is(err, store.ErrNotFound) {
				t.Fatal("missing or foreign immutable asset did not fail its actual lookup", err)
			}
			records, err := s.DB.List(ctx, "report_archive", "w")
			if err != nil || len(records) != 0 {
				t.Fatal("failed archive leaked reservation", records, err)
			}
		})
	}
}
