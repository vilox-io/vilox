package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"
)

func TestNetworkCheckRegistersActualCapturedPayloadRoots(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	w := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Privacy: map[string]any{}}
	if err = db.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	priv := privacy.New(privacy.NewMemoryKeys())
	ev, err := evidence.New(db, priv)
	if err != nil {
		t.Fatal(err)
	}
	n := netplane.New(db, ev, priv)
	defer n.Close()
	s, err := n.Open(ctx, netplane.Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{{ID: "mock-hit", Action: "mock", Path: "/result", Status: 200, Body: `{"items":[]}`}}})
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := url.Parse("http://" + s.Address)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	response, err := client.Get("http://upstream.invalid/result")
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	var flow contracts.Flow
	deadline := time.Now().Add(5 * time.Second)
	for {
		flows, e := n.BindingFlows(ctx, "w", s.BindingID)
		if e != nil {
			t.Fatal(e)
		}
		if len(flows) == 1 && flows[0].Lifecycle == "closed" {
			flow = flows[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("capture did not close", flows)
		}
		time.Sleep(time.Millisecond)
	}
	if flow.ExchangeRef == "" || flow.ResponseBodyRef == "" {
		t.Fatal("real proxy omitted payload evidence", flow)
	}
	a := contracts.Attempt{AttemptID: "a", RunID: "r", BindingID: s.BindingID, DeviceID: "device", Lifecycle: "running", Checks: []contracts.CheckResult{{ObligationID: "observed", Required: true, Source: "network", SourceStrength: "route-only", Status: "not_run"}}}
	if err = db.Put(ctx, "attempt", "a", "w", a); err != nil {
		t.Fatal(err)
	}
	o := &Orchestrator{Store: db, Net: n, Evidence: ev, Privacy: priv, Authority: authority.New(db, ev, priv, nil)}
	check, err := o.checkNetwork(ctx, w, a, map[string]any{"obligationId": "observed", "rule": "mock-hit"})
	if err != nil || check.Status != "pass" {
		t.Fatal(check, err)
	}
	if len(check.EvidenceRefs) < 3 || !reflect.DeepEqual(check.EvidenceRefs, networkCheckEvidenceRefs(check.EvidenceRefs[0], flow)) {
		t.Fatal("check did not persist its actual captured body roots", check.EvidenceRefs)
	}
	for _, id := range check.EvidenceRefs {
		if _, err = ev.Verify(ctx, id, "w"); err != nil {
			t.Fatal(id, err)
		}
	}
}

func TestNetworkCheckDependenciesReachSealedManifestAndMissingChunkFailsSeal(t *testing.T) {
	for _, damaged := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "missing-stream-chunk"}[damaged], func(t *testing.T) {
			ctx := context.Background()
			db, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			w := contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Privacy: map[string]any{}}
			if err = db.Put(ctx, "workspace", "w", "w", w); err != nil {
				t.Fatal(err)
			}
			priv := privacy.New(privacy.NewMemoryKeys())
			ev, err := evidence.New(db, priv)
			if err != nil {
				t.Fatal(err)
			}
			ids := []string{}
			for _, kind := range []string{"network_exchange", "request", "response", "decoded_request", "decoded_response", "forwarded_request", "delivered_response", "network_stream_chunk"} {
				item, e := ev.Put(ctx, "w", kind, []byte(kind), true, "raw")
				if e != nil {
					t.Fatal(e)
				}
				ids = append(ids, item.EvidenceID)
			}
			flow := contracts.Flow{ExchangeRef: ids[0], RequestBodyRef: ids[1], ResponseBodyRef: ids[2], RequestDecodedBodyRef: ids[3], ResponseDecodedBodyRef: ids[4], ForwardedRequestBodyRef: ids[5], DeliveredResponseBodyRef: ids[6], StreamEvidenceRefs: []string{ids[7], ids[2]}}
			envelope, err := ev.Put(ctx, "w", "network_flow", evidenceJSON(flow), false, "masked")
			if err != nil {
				t.Fatal(err)
			}
			refs := networkCheckEvidenceRefs(envelope.EvidenceID, flow)
			if !reflect.DeepEqual(refs, append([]string{envelope.EvidenceID}, ids...)) {
				t.Fatal("dependencies omitted or duplicated", refs)
			}
			a := contracts.Attempt{AttemptID: "a", RunID: "r", TestID: "t", DeviceID: "device", Lifecycle: "running", EvidenceComplete: true, Checks: []contracts.CheckResult{{ObligationID: "mock-hit", Required: true, Source: "network", SourceStrength: "route-only", Status: "not_run"}}}
			if err = db.Put(ctx, "attempt", "a", "w", a); err != nil {
				t.Fatal(err)
			}
			o := &Orchestrator{Store: db, Evidence: ev, Privacy: priv, Authority: authority.New(db, ev, priv, nil)}
			if _, err = o.recordCheck(ctx, w, a, "mock-hit", "network", "route-only", "pass", refs, ""); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Get(ctx, "attempt", "a", &a); err != nil {
				t.Fatal(err)
			}
			a.Lifecycle, a.SealedAt, a.Verdict = "completed", store.Now(), contracts.Verdict{Headline: "pass", ExitCode: 0}
			run := contracts.Run{RunID: "r", WorkspaceID: "w", DeviceIDs: []string{"device"}, AttemptIDs: []string{"a"}, Lifecycle: "finished", SealedAt: store.Now(), Verdict: a.Verdict}
			plan, err := makeRunPlan(run, workersup.Definition{Manifest: []workersup.ManifestTest{{TestID: "t"}}}, map[string]contracts.Device{"device": {Platform: "android", Kind: "unknown"}})
			if err != nil {
				t.Fatal(err)
			}
			if err = db.Batch(ctx, []store.Doc{{Kind: "attempt", ID: "a", Workspace: "w", Value: a}, {Kind: "run_plan", ID: "r", Workspace: "w", Value: plan}, {Kind: "run_native_scope", ID: "r", Workspace: "w", Value: emptyNativeScope(run)}, {Kind: "device", ID: "device", Value: contracts.Device{DeviceID: "device", Platform: "android"}}}, "fixture.plan", "r", nil); err != nil {
				t.Fatal(err)
			}
			if damaged {
				// Isolated corruption fixture, never a production recovery path.
				var item contracts.EvidenceItem
				if _, err = db.Get(ctx, "evidence", ids[7], &item); err != nil {
					t.Fatal(err)
				}
				if _, err = db.DB.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
					t.Fatal(err)
				}
				if _, err = db.DB.ExecContext(ctx, "DELETE FROM evidence_objects WHERE hash=?", item.Hash); err != nil {
					t.Fatal(err)
				}
				if _, err = db.DB.ExecContext(ctx, "PRAGMA foreign_keys=ON"); err != nil {
					t.Fatal(err)
				}
			}
			if err = o.sealReport(ctx, run); err != nil {
				t.Fatal(err)
			}
			report, err := o.Report(ctx, "w", "r")
			if err != nil {
				t.Fatal(err)
			}
			manifest := report["evidenceManifest"].([]any)
			if len(manifest) != len(refs) {
				t.Fatal("report lost declared dependencies", len(manifest), len(refs))
			}
			if _, err = db.Get(ctx, "run", "r", &run); err != nil {
				t.Fatal(err)
			}
			if damaged && run.Verdict.Headline != "undetermined" || !damaged && run.Verdict.Headline != "pass" {
				t.Fatal("incorrect evidence verdict", run.Verdict)
			}
		})
	}
}
