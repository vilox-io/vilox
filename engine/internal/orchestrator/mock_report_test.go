package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
)

func TestReportFreezesCanonicalMockAssetAndOriginalGeneration(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	network := netplane.New(db, ev)
	defer network.Close()
	session, err := network.Open(ctx, netplane.Session{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{{ID: "rule", Action: "mock", State: &contracts.NetworkMockStateSpec{StateID: "shared", Sequence: []contracts.NetworkMockStep{{Count: 1, Response: contracts.NetworkMockResponse{Status: 200, Body: "first"}}}, Exhaustion: "repeatLast"}}}})
	if err != nil {
		t.Fatal(err)
	}
	proxy, _ := url.Parse("http://" + session.Address)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport}).Get("http://mock.invalid/value")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if err = network.CloseSession(ctx, "w", session.SessionID); err != nil {
		t.Fatal(err)
	}
	run := contracts.Run{RunID: "r", WorkspaceID: "w", Kind: "exploration", AttemptIDs: []string{"a"}, SealedAt: store.Now(), Lifecycle: "finished"}
	attempt := contracts.Attempt{AttemptID: "a", RunID: "r", BindingID: session.BindingID, SealedAt: store.Now(), Lifecycle: "completed"}
	if err = db.Batch(ctx, []store.Doc{{Kind: "attempt", ID: "a", Workspace: "w", Value: attempt}, {Kind: "run_native_scope", ID: "r", Workspace: "w", Value: emptyNativeScope(run)}}, "fixture", "r", nil); err != nil {
		t.Fatal(err)
	}
	o := &Orchestrator{Store: db, Evidence: ev, Net: network, Authority: authority.New(db, ev, nil)}
	if err = o.sealReport(ctx, run); err != nil {
		t.Fatal(err)
	}
	var report map[string]any
	if _, err = db.Get(ctx, "report", "r", &report); err != nil {
		t.Fatal(err)
	}
	original := report["sealedPayloadBase64"].(string)
	raw, err := base64.StdEncoding.DecodeString(original)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		NetworkRuleRevisions []string                        `json:"networkRuleRevisions"`
		MockStateSnapshots   []contracts.NetworkMockSnapshot `json:"mockStateSnapshots"`
	}
	if err = json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.NetworkRuleRevisions) != 1 || payload.NetworkRuleRevisions[0] != session.RuleRevision || len(payload.MockStateSnapshots) != 1 || payload.MockStateSnapshots[0].States[0].GlobalAllocated != "1" || payload.MockStateSnapshots[0].States[0].BindingAllocated != "1" || payload.MockStateSnapshots[0].AsOf == "" {
		t.Fatal(payload)
	}
	if _, err = network.ResetMockState(ctx, "w", session.MockStates[0].StateRef, "1"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Get(ctx, "report", "r", &report); err != nil || report["sealedPayloadBase64"] != original {
		t.Fatal("report followed live head", err)
	}
}
