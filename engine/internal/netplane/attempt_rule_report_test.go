package netplane

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestFrozenAttemptRuleHistoryKeepsEffectiveOrderRemovalAndUnusedApplications(t *testing.T) {
	n := setupNet(t)
	s, b := scopedAttempt(t, n, "device", "run", "attempt", nil)
	_, foreign := scopedAttempt(t, n, "other-device", "other-run", "other-attempt", nil)
	one := registerMock(t, n, b.BindingID, Rule{ID: "first", Action: "mock", Status: 200, Body: "first"})
	other := registerMock(t, n, foreign.BindingID, Rule{ID: "foreign", Action: "mock", Status: 200, Body: "foreign"})
	client := proxyClient(t, s)
	defer client.CloseIdleConnections()
	if got := proxyText(t, client, "/home"); got != "first" {
		t.Fatal(got)
	}
	two := registerMock(t, n, b.BindingID, Rule{ID: "unused", Action: "mock", Status: 200, Body: "unused"})
	removedTwo, err := n.RemoveAttemptMock(t.Context(), "w", b.BindingID, contracts.AttemptNetUnmockParams{MockID: two.MockID})
	if err != nil {
		t.Fatal(err)
	}
	removedOne, err := n.RemoveAttemptMock(t.Context(), "w", b.BindingID, contracts.AttemptNetUnmockParams{MockID: one.MockID})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.DB.Put(t.Context(), "network_attempt_rule_head", b.BindingID, "w", attemptRuleHead{Version: "a-later-head-is-not-history", ClosedAt: "closed"}); err != nil {
		t.Fatal(err)
	}
	versions, err := n.FreezeAttemptRuleSnapshots(t.Context(), "w", []string{b.BindingID, b.BindingID})
	if err != nil {
		t.Fatal(err)
	}
	wantVersions := []string{one.Version, two.Version, removedTwo.Version, removedOne.Version}
	wantApps := [][]string{{one.MockID}, {two.MockID, one.MockID}, {one.MockID}, {}}
	if len(versions) != 4 {
		t.Fatal(versions)
	}
	for i, version := range versions {
		if version.Version != wantVersions[i] || !reflect.DeepEqual(version.Applications, wantApps[i]) || version.BindingID != b.BindingID || version.AttemptID != b.AttemptID || version.BaseRevision != b.RuleRevision {
			t.Fatal(version)
		}
		var original contracts.NetworkRuleSnapshot
		if _, err := n.DB.GetInWorkspace(t.Context(), "network_attempt_rule_snapshot", version.Version, "w", &original); err != nil || !reflect.DeepEqual(original, version) {
			t.Fatal("report changed actual version", version, original, err)
		}
	}
	refs, _, err := n.FreezeMockSnapshots(t.Context(), "w", []string{b.BindingID})
	if err != nil || len(refs) != 3 {
		t.Fatal("removed/unused revision absent", refs, err)
	}
	combined, err := n.FreezeAttemptRuleSnapshots(t.Context(), "w", []string{foreign.BindingID, b.BindingID})
	if err != nil {
		t.Fatal(err)
	}
	gotOrder := []string{}
	for _, snapshot := range combined {
		gotOrder = append(gotOrder, snapshot.Version)
	}
	if !reflect.DeepEqual(gotOrder, []string{one.Version, other.Version, two.Version, removedTwo.Version, removedOne.Version}) {
		t.Fatal("binding traversal reordered actual application/removal commits", gotOrder)
	}
}

func TestFrozenAttemptRuleHistoryRejectsMismatchedPublicationApplicationAndHash(t *testing.T) {
	for _, mode := range []string{"publication", "application", "rules-hash", "snapshot-hash"} {
		t.Run(mode, func(t *testing.T) {
			n := setupNet(t)
			_, b := scopedAttempt(t, n, "device", "run", "attempt", nil)
			applied := registerMock(t, n, b.BindingID, Rule{ID: "dynamic", Action: "mock", Status: 200, Body: "original"})
			switch mode {
			case "publication":
				var snapshot contracts.NetworkRuleSnapshot
				_, _ = n.DB.GetInWorkspace(t.Context(), "network_attempt_rule_snapshot", applied.Version, "w", &snapshot)
				snapshot.CreatedAt = "changed"
				if err := n.DB.Put(t.Context(), "network_attempt_rule_snapshot", applied.Version, "w", snapshot); err != nil {
					t.Fatal(err)
				}
			case "application":
				var application attemptRuleApplication
				_, _ = n.DB.GetInWorkspace(t.Context(), "network_rule_application", applied.MockID, "w", &application)
				application.AttemptID = "foreign"
				if err := n.DB.Put(t.Context(), "network_rule_application", applied.MockID, "w", application); err != nil {
					t.Fatal(err)
				}
			case "rules-hash":
				var revision RuleRevision
				_, _ = n.DB.GetInWorkspace(t.Context(), "network_rule_revision", applied.RuleRevision, "w", &revision)
				revision.Rules[0].Body = "rewritten"
				if err := n.DB.Put(t.Context(), "network_rule_revision", applied.RuleRevision, "w", revision); err != nil {
					t.Fatal(err)
				}
			case "snapshot-hash":
				// A matching event/document still cannot invent a combined effective hash.
				var snapshot contracts.NetworkRuleSnapshot
				_, _ = n.DB.GetInWorkspace(t.Context(), "network_attempt_rule_snapshot", applied.Version, "w", &snapshot)
				snapshot.RulesHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
				raw, _ := json.Marshal(snapshot)
				if err := n.DB.Put(t.Context(), "network_attempt_rule_snapshot", applied.Version, "w", snapshot); err != nil {
					t.Fatal(err)
				}
				if _, err := n.DB.DB.ExecContext(context.Background(), `UPDATE events SET body=? WHERE kind='network.attempt_rules_changed' AND json_extract(body,'$.version')=?`, raw, applied.Version); err != nil {
					t.Fatal(err)
				}
			}
			if versions, err := n.FreezeAttemptRuleSnapshots(t.Context(), "w", []string{b.BindingID}); err == nil {
				t.Fatal("unproven version entered report", versions)
			}
		})
	}
}
