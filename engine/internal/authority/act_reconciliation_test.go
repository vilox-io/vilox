package authority

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"reflect"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func frozenActRun(t *testing.T, a *Authority, h contracts.Hold, live, frozen []string) contracts.Hold {
	t.Helper()
	ctx := context.Background()
	var workspace contracts.Workspace
	if _, err := a.Store.Get(ctx, "workspace", "w", &workspace); err != nil {
		t.Fatal(err)
	}
	workspace.AllowedApps = map[string][]string{"android": live}
	h.OwnerKind, h.OwnerID = "run", "act-run"
	definition := map[string]any{"workspaceId": "w", "config": map[string]any{"workspaceSnapshot": map[string]any{"apps": workspace.Apps, "allowedApps": map[string][]string{"android": frozen}}}}
	docs := []store.Doc{{Kind: "workspace", ID: "w", Workspace: "w", Value: workspace}, {Kind: "hold", ID: h.HoldID, Workspace: "w", Value: h}, {Kind: "run", ID: h.OwnerID, Workspace: "w", Value: contracts.Run{RunID: h.OwnerID, WorkspaceID: "w", Kind: "regression", DefinitionHash: "act-definition"}}, {Kind: "definition", ID: "act-definition", Workspace: "w", Value: definition}, {Kind: "attempt", ID: "act-attempt", Workspace: "w", Value: contracts.Attempt{AttemptID: "act-attempt", RunID: h.OwnerID, DeviceID: h.DeviceID, HoldID: h.HoldID, EpochAtStart: h.Epoch, DefinitionHash: "act-definition"}}}
	if err := a.Store.Batch(ctx, docs, "test.act-run", h.OwnerID, nil); err != nil {
		t.Fatal(err)
	}
	return h
}
func TestAuthorActRequiresLiveAndFrozenAppIntersection(t *testing.T) {
	for _, mode := range []string{"intersection", "live-only", "frozen-only"} {
		t.Run(mode, func(t *testing.T) {
			a, p, h := rawActFixture(t, rawActApplied)
			live, frozen := []string{inputScopeSecondary}, []string{inputScopeSecondary}
			if mode == "live-only" {
				frozen = nil
			}
			if mode == "frozen-only" {
				live = nil
			}
			h = frozenActRun(t, a, h, live, frozen)
			request := tapRequest(mode)
			request.App = inputScopeSecondary
			result, err := a.ActionNative(context.Background(), "w", h.HoldID, "act-attempt", request)
			if mode == "intersection" {
				requireNativeOutcome(t, result, err, "succeeded")
				if p.requests.Load() != 1 {
					t.Fatal(result)
				}
			} else {
				requireNativeOutcome(t, result, err, "failed")
				if result.Code != "APP_CONTEXT_OUT_OF_SCOPE" || p.requests.Load() != 0 || len(result.InputRefs) != 0 {
					t.Fatal(result)
				}
			}
		})
	}
}
func TestActReconciliationAuthorizesOnlyOriginalManualOrRunOwner(t *testing.T) {
	for _, mode := range []string{"manual", "manual-view", "manual-revoked-during-query", "operator", "worker", "other-worker", "view", "expired", "revoked-during-query"} {
		t.Run(mode, func(t *testing.T) {
			a, p, h := rawActFixture(t, func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActRequest) {
				_ = json.NewEncoder(w).Encode(rawActReply(q, "unknown", "INJECTION_UNCONFIRMED"))
			})
			principal := authz.Principal{ID: "reconciler", Kind: "worker", Scopes: []string{"attempt"}, Workspaces: []string{"w"}, AttemptID: "act-attempt"}
			attempt := "act-attempt"
			if mode == "manual" || mode == "manual-view" || mode == "manual-revoked-during-query" {
				principal.ID, principal.Kind, principal.Scopes, attempt = h.PrincipalID, "client", []string{"control.manual"}, ""
			} else {
				h = frozenActRun(t, a, h, nil, nil)
			}
			switch mode {
			case "operator":
				principal.Kind, principal.Scopes = "operator", []string{"run"}
			case "other-worker":
				principal.AttemptID = "foreign-attempt"
			case "view", "manual-view":
				principal.Scopes = []string{"view"}
			case "expired":
				principal.ExpiresAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
			}
			if err := a.Store.Put(context.Background(), "principal", principal.ID, "", principal); err != nil {
				t.Fatal(err)
			}
			input, _ := a.Input(context.Background(), "w", h.HoldID, attempt, "owner-unknown", "act", rawActParams(30000), "")
			if input.Settlement != "interrupted" {
				t.Fatal(input)
			}
			p.query = func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActQuery) {
				if mode == "revoked-during-query" || mode == "manual-revoked-during-query" {
					principal.Revoked = true
					if err := a.Store.Put(context.Background(), "principal", principal.ID, "", principal); err != nil {
						t.Error(err)
					}
				}
				_ = json.NewEncoder(w).Encode(contracts.NativeActQueryResult{ActionID: q.ActionID, Status: "finished", Result: rawActReply(contracts.NativeActRequest{ActionID: q.ActionID, SessionID: q.SessionID}, "applied", "")})
			}
			result, err := a.ReconcileInput(context.Background(), "w", principal.ID, input.InputID, 0)
			allowed := mode == "operator" || mode == "worker" || mode == "manual"
			if allowed {
				if err != nil || result.Status != "resolved" {
					t.Fatal(result, err)
				}
			} else if err == nil {
				t.Fatal("foreign/revoked credential released original input", result)
			}
			d := capturedDevice(t, a, context.Background(), h.DeviceID)
			if d.Fenced == allowed || p.requests.Load() != 1 {
				t.Fatal(result, d, err)
			}
		})
	}
}
func TestActReconciliationRetainsQueryCaptureAndNeverReplays(t *testing.T) {
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"screenshot", "empty-diff", "truncated-diff", "broken-evidence", "stop-during-query", "connection-during-query"} {
		t.Run(mode, func(t *testing.T) {
			a, p, h := rawActFixture(t, func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActRequest) {
				_ = json.NewEncoder(w).Encode(rawActReply(q, "unknown", "INJECTION_UNCONFIRMED"))
			})
			params := rawActParams(30000)
			params["capture"] = "afterScreenshot"
			if mode == "empty-diff" || mode == "truncated-diff" {
				params["capture"] = "afterTreeDiff"
			}
			original, _ := a.Input(context.Background(), "w", h.HoldID, "", "query-capture", "act", params, "")
			p.query = func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActQuery) {
				result := rawActReply(contracts.NativeActRequest{ActionID: q.ActionID, SessionID: q.SessionID}, "applied", "VERIFY_FAILED")
				result.After = contracts.NativeActAfter{CaptureSeq: "device-capture-38", AppContext: inputScopePrimary, Screenshot: base64.StdEncoding.EncodeToString(pngBytes.Bytes())}
				if mode == "broken-evidence" {
					result.After.Screenshot = "bad-base64"
				}
				if mode == "empty-diff" || mode == "truncated-diff" {
					result.After.Screenshot = ""
					result.After.TreeDiff = []contracts.NativeActDiffEntry{}
					result.After.TreeDiffTruncated = mode == "truncated-diff"
					if mode == "truncated-diff" {
						result.After.TreeDiff = []contracts.NativeActDiffEntry{{Change: "changed", NodeRef: "limited-node"}}
					}
				}
				if mode == "stop-during-query" {
					d := capturedDevice(t, a, context.Background(), h.DeviceID)
					lock := a.lane(h.DeviceID)
					lock.Lock()
					_, err := a.beginStopLocked(context.Background(), "w", d)
					lock.Unlock()
					if err != nil {
						t.Error(err)
					}
				}
				if mode == "connection-during-query" {
					d := capturedDevice(t, a, context.Background(), h.DeviceID)
					d.PlatformIdentityRef = "replacement"
					if err := a.Store.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
						t.Error(err)
					}
				}
				if mode == "empty-diff" {
					// The device explicitly supplies an empty diff. An absent raw
					// field is metadata, and cannot stand in for this evidence.
					raw, _ := json.Marshal(contracts.NativeActQueryResult{ActionID: q.ActionID, Status: "finished", Result: result})
					var value map[string]any
					_ = contracts.DecodeJSON(raw, &value)
					value["result"].(map[string]any)["after"].(map[string]any)["treeDiff"] = []any{}
					_ = json.NewEncoder(w).Encode(value)
					return
				}
				_ = json.NewEncoder(w).Encode(contracts.NativeActQueryResult{ActionID: q.ActionID, Status: "finished", Result: result})
			}
			proof, err := a.ReconcileInput(context.Background(), "w", h.PrincipalID, original.InputID, 0)
			if mode == "connection-during-query" {
				if err == nil {
					t.Fatal(proof)
				}
				return
			}
			if err != nil || proof.Status != "resolved" || proof.Result == nil || proof.Result.Effect != "applied" || proof.Result.Failure != "VERIFY_FAILED" {
				t.Fatal(proof, err)
			}
			assertActSQLHasNoRawCapture(t, a)
			d := capturedDevice(t, a, context.Background(), h.DeviceID)
			if d.Fenced != (mode == "stop-during-query") {
				t.Fatal("proof/evidence/stop changed fence semantics", proof, d)
			}
			if mode == "broken-evidence" {
				if proof.EvidenceFailure != "ACT_EVIDENCE_FAILED" || len(proof.EvidenceRefs) != 0 {
					t.Fatal(proof)
				}
			} else {
				if len(proof.EvidenceRefs) != 1 {
					t.Fatal(proof)
				}
				body, item, release, err := a.Evidence.ReadModelOwned(context.Background(), proof.EvidenceRefs[0], "w")
				if err != nil {
					t.Fatal(err)
				}
				release()
				if item.CaptureSeq != "device-capture-38" || item.AppContext != inputScopePrimary || item.AfterInput != original.InputID || item.Truncated != (mode == "truncated-diff") {
					t.Fatal(item)
				}
				if mode == "screenshot" && !bytes.Equal(body, pngBytes.Bytes()) {
					t.Fatal("capture bytes changed")
				}
			}
			var retained contracts.NativeInput
			if _, err := a.Store.Get(context.Background(), "input", original.InputID, &retained); err != nil || !reflect.DeepEqual(retained, original) {
				t.Fatal("proof rewrote unknown", retained, err)
			}
			duplicate, err := a.Input(context.Background(), "w", h.HoldID, "", original.InputID, "act", params, "")
			if err == nil || duplicate.Settlement != "interrupted" || p.requests.Load() != 1 {
				t.Fatal("reconciliation replayed input", duplicate, err)
			}
		})
	}
}
