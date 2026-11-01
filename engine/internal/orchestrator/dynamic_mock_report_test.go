package orchestrator

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
)

func TestDynamicMockReportAndArchivePreserveActualEffectiveHistory(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	network := netplane.New(db, ev)
	defer network.Close()
	network.Routes = proxyroute.New(db, map[string]proxyroute.Adapter{"android": &managedRouteProbe{}}, "fixture", network.ClaimProxyRoute, network.VerifyProxyListener)
	session, err := network.Open(ctx, netplane.Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{}})
	if err != nil {
		t.Fatal(err)
	}
	device := contracts.Device{DeviceID: "device", Platform: "android", Kind: "simulator", PlatformIdentityRef: "fixture", DebugTarget: "fixture"}
	if _, err := network.PrepareProxyRoute(ctx, "w", session.SessionID, device, contracts.ProxyRouteRequest{Kind: "reverse", DevicePort: 18899}); err != nil {
		t.Fatal(err)
	}
	if _, err := network.Borrow(ctx, "w", session.SessionID, "device", "run"); err != nil {
		t.Fatal(err)
	}
	binding, err := network.ActivateRun(ctx, "w", "device", "run", session.SessionID, "attempt", contracts.NetworkEndpointClient{AppID: "app", DefinitionHash: "definition", ClientGeneration: "1"}, "", []netplane.Rule{{ID: "base", Action: "mock", Status: 200, Body: "base"}})
	if err != nil {
		t.Fatal(err)
	}
	run := contracts.Run{RunID: "run", WorkspaceID: "w", Kind: "exploration", AttemptIDs: []string{"attempt"}, Lifecycle: "running"}
	attempt := contracts.Attempt{AttemptID: "attempt", RunID: run.RunID, DeviceID: "device", BindingID: binding.BindingID, Lifecycle: "running"}
	if err := db.Batch(ctx, []store.Doc{{Kind: "run", ID: run.RunID, Workspace: "w", Value: run}, {Kind: "attempt", ID: attempt.AttemptID, Workspace: "w", Value: attempt}}, "fixture", "run", nil); err != nil {
		t.Fatal(err)
	}
	first, err := network.RegisterAttemptMock(ctx, "w", binding.BindingID, contracts.AttemptNetMockParams{Rules: []netplane.Rule{{ID: "first", Action: "mock", Status: 200, Body: "Token=original; exact=9007199254740993"}}})
	if err != nil {
		t.Fatal(err)
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err := db.GetInWorkspace(ctx, "network_endpoint", binding.EndpointID, "w", &endpoint); err != nil {
		t.Fatal(err)
	}
	proxy, _ := url.Parse("http://" + endpoint.HostAddress)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport}).Get("http://fixture.invalid/value")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || string(body) != "Token=original; exact=9007199254740993" {
		t.Fatal(string(body), err)
	}
	unused, err := network.RegisterAttemptMock(ctx, "w", binding.BindingID, contracts.AttemptNetMockParams{Rules: []netplane.Rule{{ID: "unused", Action: "mock", State: &contracts.NetworkMockStateSpec{Exhaustion: "repeatLast", Sequence: []contracts.NetworkMockStep{{Count: 1, Response: contracts.NetworkMockResponse{Status: 201, Body: "never-hit"}}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	removeUnused, err := network.RemoveAttemptMock(ctx, "w", binding.BindingID, contracts.AttemptNetUnmockParams{MockID: unused.MockID})
	if err != nil {
		t.Fatal(err)
	}
	removeFirst, err := network.RemoveAttemptMock(ctx, "w", binding.BindingID, contracts.AttemptNetUnmockParams{MockID: first.MockID})
	if err != nil {
		t.Fatal(err)
	}
	expectedVersions := []string{first.Version, unused.Version, removeUnused.Version, removeFirst.Version}
	expectedApps := [][]string{{first.MockID}, {unused.MockID, first.MockID}, {first.MockID}, {}}
	originals := map[string][]byte{}
	for _, version := range expectedVersions {
		var raw json.RawMessage
		if _, err := db.GetInWorkspace(ctx, "network_attempt_rule_snapshot", version, "w", &raw); err != nil {
			t.Fatal(err)
		}
		originals["network/snapshots/"+version+".json"] = raw
	}
	for _, application := range []string{first.MockID, unused.MockID} {
		var raw json.RawMessage
		if _, err := db.GetInWorkspace(ctx, "network_rule_application", application, "w", &raw); err != nil {
			t.Fatal(err)
		}
		originals["network/applications/"+application+".json"] = raw
	}
	for _, revision := range []string{binding.RuleRevision, first.RuleRevision, unused.RuleRevision} {
		var raw json.RawMessage
		if _, err := db.GetInWorkspace(ctx, "network_rule_revision", revision, "w", &raw); err != nil {
			t.Fatal(err)
		}
		originals["network/rules/"+revision+".json"] = raw
	}
	before, err := db.NetworkRuleSnapshotRecords(ctx, "w", binding.BindingID)
	if err != nil {
		t.Fatal(err)
	}
	if err := network.CloseAttempt(ctx, "w", session.SessionID, "device", run.RunID, attempt.AttemptID); err != nil {
		t.Fatal(err)
	}
	attempt.Lifecycle, attempt.SealedAt = "completed", store.Now()
	run.Lifecycle, run.SealedAt = "finished", store.Now()
	if err := db.Batch(ctx, []store.Doc{{Kind: "attempt", ID: attempt.AttemptID, Workspace: "w", Value: attempt}, {Kind: "run_native_scope", ID: run.RunID, Workspace: "w", Value: emptyNativeScope(run)}}, "fixture.sealed", run.RunID, nil); err != nil {
		t.Fatal(err)
	}
	o := &Orchestrator{Store: db, Evidence: ev, Net: network, Authority: authority.New(db, ev, nil)}
	if err := o.sealReport(ctx, run); err != nil {
		t.Fatal(err)
	}
	report, err := o.Report(ctx, "w", run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := base64.StdEncoding.DecodeString(report["sealedPayloadBase64"].(string))
	if err != nil || digest.Hash(sealed) != report["manifestHash"] {
		t.Fatal(err)
	}
	var payload struct {
		NetworkRuleSnapshots []contracts.NetworkRuleSnapshot `json:"networkRuleSnapshots"`
		NetworkRuleRevisions []string                        `json:"networkRuleRevisions"`
		MockStateSnapshots   []contracts.NetworkMockSnapshot `json:"mockStateSnapshots"`
	}
	if err := contracts.DecodeJSON(sealed, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.NetworkRuleSnapshots) != 4 || len(payload.NetworkRuleRevisions) != 3 {
		t.Fatal(payload)
	}
	for i, snapshot := range payload.NetworkRuleSnapshots {
		if snapshot.Version != expectedVersions[i] || !reflect.DeepEqual(snapshot.Applications, expectedApps[i]) {
			t.Fatal("effective order/removal lost", snapshot)
		}
	}
	unusedCounter := false
	for _, state := range payload.MockStateSnapshots {
		if state.RuleRevision == unused.RuleRevision {
			unusedCounter = len(state.States) == 1 && state.States[0].GlobalAllocated == "0" && state.States[0].BindingAllocated == "0"
		}
	}
	if !unusedCounter {
		t.Fatal("unused registration/counter lost", payload.MockStateSnapshots)
	}
	// A newer live head cannot become part of already sealed history or assets.
	if err := db.Put(ctx, "network_attempt_rule_head", binding.BindingID, "w", map[string]any{"version": "unsealed_latest_head", "closedAt": store.Now()}); err != nil {
		t.Fatal(err)
	}
	archive, err := ev.ExportDownload(ctx, "w", run.RunID, "reader", report)
	if err != nil {
		t.Fatal(err)
	}
	var zipBytes bytes.Buffer
	for offset := int64(0); offset < archive.ByteLength; {
		chunk, release, err := ev.ReadArchive(ctx, "w", "reader", archive.ArchiveID, offset)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(chunk.Base64)
		release()
		if err != nil {
			t.Fatal(err)
		}
		zipBytes.Write(raw)
		offset += int64(len(raw))
	}
	if digest.Hash(zipBytes.Bytes()) != archive.Sha256 {
		t.Fatal("archive hash changed")
	}
	reader, err := zip.NewReader(bytes.NewReader(zipBytes.Bytes()), int64(zipBytes.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, file := range reader.File {
		read, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(read)
		read.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[file.Name] = raw
	}
	var manifest struct {
		Objects map[string]string `json:"objects"`
	}
	if err := contracts.DecodeJSON(files["manifest.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	for path, original := range originals {
		if !bytes.Equal(files[path], original) || manifest.Objects[path] != digest.Hash(original) {
			t.Fatal("original dynamic asset/hash missing", path)
		}
	}
	var exported map[string]any
	if err := contracts.DecodeJSON(files["report.json"], &exported); err != nil || exported["sealedPayloadBase64"] != report["sealedPayloadBase64"] || exported["manifestHash"] != report["manifestHash"] {
		t.Fatal("archive rewrote sealed history", err)
	}
	after, err := db.NetworkRuleSnapshotRecords(ctx, "w", binding.BindingID)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("sealing/export fabricated application events", err)
	}
}

func TestDynamicMockReportRejectsAnotherRunOrAttemptBinding(t *testing.T) {
	for _, mode := range []string{"run", "attempt"} {
		t.Run(mode, func(t *testing.T) {
			db, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			ctx := t.Context()
			base := netplane.RuleRevision{Revision: "base", WorkspaceID: "w", Rules: []netplane.Rule{}, RulesHash: digest.Hash([]byte("[]"))}
			binding := contracts.Binding{BindingID: "binding", OwnerScope: "run", OwnerID: "run", AttemptID: "attempt", RuleRevision: base.Revision, ScopeHash: base.RulesHash}
			if mode == "run" {
				binding.OwnerID = "another-run"
			}
			snapshot := contracts.NetworkRuleSnapshot{Version: "snapshot", BindingID: binding.BindingID, AttemptID: binding.AttemptID, BaseRevision: base.Revision, Applications: []string{}, RulesHash: digest.Hash([]byte("null")), CreatedAt: store.Now()}
			if err := db.Batch(ctx, []store.Doc{{Kind: "network_rule_revision", ID: base.Revision, Workspace: "w", Value: base}, {Kind: "binding", ID: binding.BindingID, Workspace: "w", Value: binding}, {Kind: "network_attempt_rule_snapshot", ID: snapshot.Version, Workspace: "w", Value: snapshot}}, "network.attempt_rules_changed", binding.AttemptID, snapshot); err != nil {
				t.Fatal(err)
			}
			attempt := contracts.Attempt{AttemptID: "attempt", RunID: "run", BindingID: binding.BindingID}
			if mode == "attempt" {
				attempt.AttemptID = "another-attempt"
			}
			network := netplane.New(db, nil)
			defer network.Close()
			o := &Orchestrator{Store: db, Net: network}
			if snapshots, err := o.reportRuleSnapshots(ctx, contracts.Run{RunID: "run", WorkspaceID: "w"}, []contracts.Attempt{attempt}); err == nil {
				t.Fatal("foreign immutable history entered run report", snapshots)
			}
		})
	}
}
