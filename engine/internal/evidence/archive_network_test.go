package evidence

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestArchiveCarriesOnlyOriginalNetworkRulesAndAllocation(t *testing.T) {
	s, _ := evidenceFixture(t)
	ctx := context.Background()
	const revision = "rules_original"
	asset := map[string]any{"revision": revision, "workspaceId": "w", "rulesHash": "fixed", "rules": []any{map[string]any{"id": "rule", "action": "mock", "body": "original"}}}
	if err := s.DB.Put(ctx, "network_rule_revision", revision, "w", asset); err != nil {
		t.Fatal(err)
	}
	var original json.RawMessage
	if _, err := s.DB.GetInWorkspace(ctx, "network_rule_revision", revision, "w", &original); err != nil {
		t.Fatal(err)
	}
	flow := contracts.Flow{FlowID: "flow_original", SessionID: "session", BindingID: "binding", DeviceID: "device", Generation: "1", Method: "GET", URL: "https://api.invalid/", SourceLevel: "L2", At: store.Now(), Lifecycle: "closed", RuleID: "rule", RuleRevision: revision,
		MockState: &contracts.NetworkMockDecision{StateRef: "mockstate_original", Generation: "1", Ordinal: "7", ResponseIndex: 0, Outcome: "mock", ProgramHash: strings.Repeat("a", 64), RuleRevision: revision, RuleID: "rule", BindingID: "binding"}}
	if err := s.DB.Put(ctx, "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	item, err := s.PutFlow(ctx, "w", flow.FlowID)
	if err != nil {
		t.Fatal(err)
	}
	// Live state has since changed; export must never turn that into history.
	if err := s.DB.Put(ctx, "network_mock_state", "mockstate_original", "w", map[string]any{"headGeneration": "900"}); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"networkRuleRevisions": []string{revision}, "evidence": []string{item.EvidenceID}, "business": map[string]any{"ruleRevision": "not-an-internal-reference"}})
	report := map[string]any{"manifestHash": contentHash(payload), "sealedPayloadBase64": base64.StdEncoding.EncodeToString(payload), "networkRuleRevisions": []string{"unsealed-copy"}, "evidence": []string{item.EvidenceID}}
	archive, err := s.ExportDownload(ctx, "w", "run", "reader", report)
	if err != nil {
		t.Fatal(err)
	}
	raw := archiveBytesTest(t, s, ctx, "w", "reader", archive)
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, file := range z.File {
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[file.Name] = data
	}
	assetName := "network/rules/" + revision + ".json"
	if !bytes.Equal(files[assetName], original) {
		t.Fatal("original rule asset missing or changed")
	}
	var captured contracts.Flow
	if json.Unmarshal(files["evidence/"+item.EvidenceID], &captured) != nil || captured.MockState == nil || *captured.MockState != *flow.MockState {
		t.Fatal("allocation history changed", captured.MockState)
	}
	if len(files) != 5 || files["network/rules/unsealed-copy.json"] != nil {
		t.Fatal("unrelated or live state exported", files)
	}
	var manifest struct {
		Objects map[string]string `json:"objects"`
	}
	if json.Unmarshal(files["manifest.json"], &manifest) != nil || manifest.Objects[assetName] != contentHash(original) {
		t.Fatal("rule asset absent from archive manifest")
	}
}

func TestArchiveNetworkRuleClosureRejectsMissingForeignAndUnsafeAssets(t *testing.T) {
	for _, mode := range []string{"missing", "foreign", "unsafe", "wrong-identity"} {
		t.Run(mode, func(t *testing.T) {
			s, _ := evidenceFixture(t)
			ctx := context.Background()
			ref := "rules_original"
			if mode == "unsafe" {
				ref = "../other"
			}
			if mode == "foreign" || mode == "wrong-identity" {
				workspace, identity := "w", ref
				if mode == "foreign" {
					workspace = "another"
				} else {
					identity = "different"
				}
				if err := s.DB.Put(ctx, "network_rule_revision", ref, workspace, map[string]any{"revision": identity, "workspaceId": workspace}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.ExportDownload(ctx, "w", "run", "reader", map[string]any{"networkRuleRevisions": []string{ref}}); err == nil {
				t.Fatal("invalid rule closure exported")
			}
			rows, err := s.DB.List(ctx, "report_archive", "w")
			if err != nil || len(rows) != 0 {
				t.Fatal("failed export leaked its reservation", rows, err)
			}
		})
	}
}

func TestArchiveNetworkManifestNeverMergesMutableEnvelopeFields(t *testing.T) {
	payload := base64.StdEncoding.EncodeToString([]byte(`{"goal":"original"}`))
	refs, err := reportArchiveRules(map[string]any{"sealedPayloadBase64": payload, "networkRuleRevisions": []any{"unsealed-copy"}})
	if err != nil || len(refs) != 0 {
		t.Fatal("unsealed envelope field entered the original reference set", refs, err)
	}
}
