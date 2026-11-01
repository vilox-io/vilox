package authority

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"os"
	"reflect"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
	"dev.vilox/engine/internal/store"
)

func TestAuthorActionsUseOneActWithoutHostCapture(t *testing.T) {
	for _, kind := range []string{"tap", "longPress", "doubleTap", "type", "setChecked", "drag", "pinch", "scroll"} {
		t.Run(kind, func(t *testing.T) {
			var captured atomic.Pointer[contracts.NativeActRequest]
			a, p, h := rawActFixture(t, func(w http.ResponseWriter, r *http.Request, q contracts.NativeActRequest) {
				captured.Store(&q)
				rawActApplied(w, r, q)
			})
			request := contracts.NativeActionRequest{OperationID: kind, Action: kind, App: inputScopePrimary, Selector: map[string]any{"id": "login"}, TimeoutMs: 30000}
			switch kind {
			case "type":
				request.Text = ""
				request.Replace = boolRef(true)
			case "setChecked":
				request.Checked = boolRef(false)
			case "drag":
				request.TargetSelector = map[string]any{"id": "destination"}
			case "pinch":
				request.Scale = 0.5
			case "scroll":
				request.Direction = "up"
			}
			result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
			if err != nil || result.Status != "succeeded" || result.Act == nil || result.Act.Effect != "applied" || len(result.InputRefs) != 1 || len(result.ObservationRefs) != 0 || len(result.EvidenceRefs) != 0 || p.requests.Load() != 1 || p.contexts.Load() != 0 {
				t.Fatal(result, err)
			}
			actual := *captured.Load()
			if actual.ActionID != result.InputRefs[0] || actual.App != request.App || actual.TimeoutMs < 1 || actual.TimeoutMs > request.TimeoutMs {
				t.Fatal(actual)
			}
			if kind == "scroll" {
				if actual.Action.Kind != "swipe" || actual.Action.Direction != "up" {
					t.Fatal(actual)
				}
			} else if actual.Action.Kind != kind {
				t.Fatal(actual)
			}
			if kind == "longPress" && actual.Action.DurationMs != 1500 {
				t.Fatal(actual)
			}
			if kind == "setChecked" && (actual.Action.Checked == nil || *actual.Action.Checked) {
				t.Fatal(actual)
			}
			if kind == "type" && (actual.Action.Text != "" || actual.Action.Mode != "replace") {
				t.Fatal(actual)
			}
			if kind == "drag" && !reflect.DeepEqual(actual.Action.To.Selector, request.TargetSelector) {
				t.Fatal(actual)
			}
			if actual.Target.Selector == nil || len(actual.Target.Point) != 0 {
				t.Fatal("author action became a host coordinate", actual)
			}
			again, err := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
			if err != nil || !reflect.DeepEqual(again, result) || p.requests.Load() != 1 {
				t.Fatal(again, err)
			}
		})
	}
}

func TestAuthorActPreservesCrossAppAuthorizationAndCurrentAppDefault(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "current", true: "explicit"}[explicit], func(t *testing.T) {
			a, p, h := rawActFixture(t, rawActApplied)
			var workspace contracts.Workspace
			_, _ = a.Store.Get(context.Background(), "workspace", "w", &workspace)
			workspace.AllowedApps = map[string][]string{"android": {inputScopeSecondary}}
			if err := a.Store.Put(context.Background(), "workspace", "w", "w", workspace); err != nil {
				t.Fatal(err)
			}
			p.app = inputScopeSecondary
			request := tapRequest("cross-app")
			if explicit {
				request.App = inputScopeSecondary
			}
			result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
			if err != nil || result.Status != "succeeded" || p.requests.Load() != 1 || p.contexts.Load() != map[bool]int32{false: 1, true: 0}[explicit] {
				t.Fatal(result, err, p.contexts.Load())
			}
			var input contracts.NativeInput
			_, _ = a.Store.Get(context.Background(), "input", result.InputRefs[0], &input)
			payload := input.Payload.(map[string]any)
			want := inputScopeSecondary
			if explicit {
				want = inputScopeSecondary
			}
			if payload["app"] != want {
				t.Fatal(input)
			}
			forbidden := request
			forbidden.OperationID = "foreign"
			forbidden.App = "dev.foreign"
			outcome, err := a.ActionNative(context.Background(), "w", h.HoldID, "", forbidden)
			if err != nil || outcome.Code != "APP_CONTEXT_OUT_OF_SCOPE" || outcome.Status != "failed" || p.requests.Load() != 1 {
				t.Fatal(outcome, err)
			}
		})
	}
}

func TestAuthorActEvidenceAndVerificationDoNotRewriteEffect(t *testing.T) {
	for _, capture := range []string{"afterScreenshot", "afterTreeDiff", "broken-evidence", "truncated-diff", "verify-failed", "noop", "unknown-with-capture"} {
		t.Run(capture, func(t *testing.T) {
			var pngBytes bytes.Buffer
			if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
				t.Fatal(err)
			}
			a, p, h := rawActFixture(t, func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActRequest) {
				result := rawActReply(q, "applied", "")
				switch capture {
				case "verify-failed":
					result.Failure = "VERIFY_FAILED"
				case "noop":
					result.Effect = "not_applied"
				case "unknown-with-capture":
					result.Effect, result.Failure = "unknown", "INJECTION_UNCONFIRMED"
					result.After = contracts.NativeActAfter{CaptureSeq: "real-frame-5", AppContext: q.App, Screenshot: base64.StdEncoding.EncodeToString(pngBytes.Bytes())}
				case "afterScreenshot":
					result.After = contracts.NativeActAfter{CaptureSeq: "real-frame-5", AppContext: q.App, Screenshot: base64.StdEncoding.EncodeToString(pngBytes.Bytes())}
				case "broken-evidence":
					result.After = contracts.NativeActAfter{CaptureSeq: "real-frame-5", AppContext: q.App, Screenshot: "not-base64"}
				default:
					result.After = contracts.NativeActAfter{CaptureSeq: "real-frame-5", AppContext: q.App, TreeDiff: []contracts.NativeActDiffEntry{{Change: "changed", NodeRef: "node-1", Text: "changed"}}, TreeDiffTruncated: capture == "truncated-diff"}
				}
				_ = json.NewEncoder(w).Encode(result)
			})
			request := tapRequest(capture)
			request.App = inputScopePrimary
			if capture == "afterScreenshot" || capture == "broken-evidence" || capture == "unknown-with-capture" {
				request.Capture = "afterScreenshot"
			}
			if capture == "afterTreeDiff" || capture == "truncated-diff" {
				request.Capture = "afterTreeDiff"
			}
			if capture == "verify-failed" {
				request.Verify = contracts.NativeActVerify{Kind: "gone"}
			}
			result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
			want := "succeeded"
			if capture == "noop" {
				want = "noop"
			}
			if capture == "verify-failed" || capture == "broken-evidence" || capture == "truncated-diff" {
				want = "partial"
			}
			if capture == "unknown-with-capture" {
				want = "interrupted"
			}
			if result.Status != want || result.Act == nil || p.requests.Load() != 1 {
				t.Fatal(result, err)
			}
			if result.Act.After.Screenshot != "" || result.Act.After.TreeDiff != nil || result.Act.After.TreeDiffTruncated {
				t.Fatal("author outcome retained wire capture", result)
			}
			assertActSQLHasNoRawCapture(t, a)
			if want == "partial" && err != nil {
				t.Fatal("finish must persist author failure, not discard its outcome", err)
			}
			if capture != "noop" && capture != "unknown-with-capture" && result.Act.Effect != "applied" {
				t.Fatal("evidence/verify erased applied", result)
			}
			if capture == "afterScreenshot" || capture == "afterTreeDiff" || capture == "truncated-diff" || capture == "unknown-with-capture" {
				if len(result.EvidenceRefs) != 1 {
					t.Fatal(result)
				}
				body, item, release, err := a.Evidence.ReadModelOwned(context.Background(), result.EvidenceRefs[0], "w")
				if err != nil {
					t.Fatal(err)
				}
				release()
				if (capture == "afterScreenshot" || capture == "unknown-with-capture") && (!bytes.Equal(body, pngBytes.Bytes()) || item.CaptureSeq != "real-frame-5" || item.AppContext != request.App) {
					t.Fatal(item)
				}
				refs, err := a.Store.LiveObservationEvidenceRefs(context.Background(), "w")
				if err != nil || len(refs) != 1 || refs[0] != item.EvidenceID {
					t.Fatal("Act capture not retained by original hold", refs, err)
				}
			}
		})
	}
}

func TestUnknownActReconciliationUsesOriginalLedgerAndSurvivesEngineRecovery(t *testing.T) {
	for _, recovery := range []bool{false, true} {
		t.Run(map[bool]string{false: "same-process", true: "recovery"}[recovery], func(t *testing.T) {
			var first atomic.Bool
			a, p, h := rawActFixture(t, func(w http.ResponseWriter, r *http.Request, q contracts.NativeActRequest) {
				if first.CompareAndSwap(false, true) {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
					return
				}
				rawActApplied(w, r, q)
			})
			p.query = func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActQuery) {
				_ = json.NewEncoder(w).Encode(contracts.NativeActQueryResult{ActionID: q.ActionID, Status: "finished", Result: contracts.NativeActResult{ActionID: q.ActionID, SessionID: q.SessionID, Effect: "applied", Timing: contracts.NativeActTiming{}}})
			}
			request := tapRequest("lost-author-act")
			request.App = inputScopePrimary
			outcome, err := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
			if err != nil || outcome.Status != "interrupted" || len(outcome.InputRefs) != 1 {
				t.Fatal(outcome, err)
			}
			var original contracts.NativeInput
			_, _ = a.Store.Get(context.Background(), "input", outcome.InputRefs[0], &original)
			if recovery {
				a = reopenActAuthority(t, a, p)
			}
			proof, err := a.ReconcileInput(context.Background(), "w", h.PrincipalID, original.InputID, 0)
			if err != nil || proof.Status != "resolved" || proof.Result == nil || proof.Result.Effect != "applied" || proof.SessionID != original.SessionID || proof.ActionID != original.InputID || p.requests.Load() != 1 || p.queries.Load() != 1 {
				t.Fatal(proof, err)
			}
			var retained contracts.NativeInput
			_, _ = a.Store.Get(context.Background(), "input", original.InputID, &retained)
			if !reflect.DeepEqual(retained, original) {
				t.Fatal("query rewrote unknown history", retained, original)
			}
			device := capturedDevice(t, a, context.Background(), h.DeviceID)
			if device.Fenced || device.ActiveInputID != "" {
				t.Fatal("proven terminal action left lane isolated", device)
			}
			again, err := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
			if err != nil || again.Status != "interrupted" || p.requests.Load() != 1 {
				t.Fatal("original author action replayed or silently passed", again, err)
			}
			if recovery {
				a = reopenActAuthority(t, a, p)
			}
			if _, err := a.ReconcileInput(context.Background(), "w", h.PrincipalID, original.InputID, 0); err != nil || p.queries.Load() != 1 {
				t.Fatal("durable proof was discarded", err)
			}
			request.OperationID = "new-after-proof"
			next, err := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
			if err != nil || next.Status != "succeeded" || p.requests.Load() != 2 {
				t.Fatal(next, err)
			}
		})
	}
}

func TestActReconciliationRejectsForeignOwnerSessionAndUnprovenCompletion(t *testing.T) {
	for _, state := range []string{"running", "unknown", "finished-unknown", "wrong-session", "foreign-owner", "stop-before-query", "commit-failure"} {
		t.Run(state, func(t *testing.T) {
			a, p, h := rawActFixture(t, func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActRequest) {
				_ = json.NewEncoder(w).Encode(rawActReply(q, "unknown", "INJECTION_UNCONFIRMED"))
			})
			input, _ := a.Input(context.Background(), "w", h.HoldID, "", "uncertain", "act", rawActParams(30000), "")
			p.query = func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActQuery) {
				result := contracts.NativeActQueryResult{ActionID: q.ActionID, Status: state}
				switch state {
				case "finished-unknown", "wrong-session", "foreign-owner", "stop-before-query", "commit-failure":
					result.Status = "finished"
					result.Result = rawActReply(contracts.NativeActRequest{ActionID: q.ActionID, SessionID: q.SessionID}, "applied", "")
					if state == "wrong-session" {
						result.Result.SessionID = "foreign"
					}
					if state == "finished-unknown" {
						result.Result.Effect = "unknown"
					}
				}
				_ = json.NewEncoder(w).Encode(result)
			}
			if state == "stop-before-query" {
				d := capturedDevice(t, a, context.Background(), h.DeviceID)
				lock := a.lane(d.DeviceID)
				lock.Lock()
				_, err := a.beginStopLocked(context.Background(), "w", d)
				lock.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
			if state == "commit-failure" {
				if _, err := a.Store.DB.Exec(`CREATE TRIGGER reject_reconciliation BEFORE INSERT ON events WHEN NEW.kind='input.reconciled' BEGIN SELECT RAISE(ABORT,'proof unavailable'); END;`); err != nil {
					t.Fatal(err)
				}
			}
			owner := h.PrincipalID
			if state == "foreign-owner" {
				owner = "another-principal"
			}
			proof, err := a.ReconcileInput(context.Background(), "w", owner, input.InputID, 0)
			if state == "foreign-owner" || state == "wrong-session" || state == "commit-failure" {
				if err == nil {
					t.Fatal(proof)
				}
			} else if err != nil {
				t.Fatal(proof, err)
			}
			d := capturedDevice(t, a, context.Background(), h.DeviceID)
			if !d.Fenced || d.ActiveInputID != input.InputID || p.requests.Load() != 1 {
				t.Fatal("unproven/stop/failed commit reopened lane", proof, d, err)
			}
			if state == "foreign-owner" && p.queries.Load() != 0 {
				t.Fatal("foreign owner queried device")
			}
		})
	}
}

func TestActPreflightRejectsUnsupportedCapabilityBeforeDurableInput(t *testing.T) {
	for _, field := range []string{"actions", "selector", "regex", "type", "capture"} {
		t.Run(field, func(t *testing.T) {
			a, p, h := rawActFixture(t, rawActApplied)
			d := capturedDevice(t, a, context.Background(), h.DeviceID)
			cap := d.Capabilities["act"]
			params := rawActParams(30000)
			switch field {
			case "actions":
				cap.ActSupport.Actions = []string{"key"}
			case "selector":
				cap.ActSupport.SelectorFields = []string{"text"}
			case "regex":
				cap.ActSupport.RegexDialect = "none"
				params["target"] = map[string]any{"selector": map[string]any{"text": map[string]any{"mode": "regex", "pattern": "^x$"}}}
			case "type":
				cap.ActSupport.TypeModes = []string{"replace"}
				params["action"] = map[string]any{"kind": "type", "text": "", "mode": "append"}
			case "capture":
				params["capture"] = "afterScreenshot"
				cap.ActSupport.CaptureKinds = []string{"none"}
			}
			d.Capabilities["act"] = cap
			if err := a.Store.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
				t.Fatal(err)
			}
			input, err := a.Input(context.Background(), "w", h.HoldID, "", "unsupported", "act", params, "")
			if err == nil || input.InputID != "" || p.requests.Load() != 0 {
				t.Fatal(input, err)
			}
		})
	}
}

func TestHarmonyActPreflightUsesSharedRegexSubset(t *testing.T) {
	raw, err := os.ReadFile("../../../contracts/testdata/native-regex-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Name, Pattern, Flags string
			Supported            bool
		}
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, test := range fixture.Cases {
		t.Run(test.Name, func(t *testing.T) {
			selector := map[string]any{"text": map[string]any{"mode": "regex", "pattern": test.Pattern, "flags": test.Flags}}
			err := validateActSelector(selector, fullActSupport(), "harmony")
			// Syntax validation is the same owning-boundary parser used in dispatch.
			if syntax := uiselect.ValidatePortable(selector); syntax != nil {
				err = syntax
			}
			if (err == nil) != test.Supported {
				t.Fatal(test.Pattern, test.Flags, test.Supported, err)
			}
		})
	}
}

func TestAuthorActPreservesEmptyTextVerificationAndAppendModes(t *testing.T) {
	for _, mode := range []string{"replace", "append", "default", "scroll"} {
		t.Run(mode, func(t *testing.T) {
			a, p, h := rawActFixture(t, rawActApplied)
			verify := contracts.NativeActVerify{Kind: "valueEquals", Value: ""}
			if mode == "scroll" {
				result, err := a.ScrollNative(context.Background(), "w", h.HoldID, "", contracts.NativeScrollRequest{OperationID: mode, Selector: map[string]any{"id": "target"}, App: inputScopePrimary, Verify: verify, TimeoutMs: 30000})
				requireNativeOutcome(t, result, err, "succeeded")
			} else {
				request := tapRequest(mode)
				request.Action = "type"
				request.Text = ""
				request.Verify = verify
				request.App = inputScopePrimary
				if mode != "default" {
					request.Replace = boolRef(mode == "replace")
				}
				result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
				requireNativeOutcome(t, result, err, "succeeded")
			}
			wire := *p.wire.Load()
			actual := wire["verify"].(map[string]any)
			value, present := actual["value"]
			if !present || value != "" {
				t.Fatal("empty verification became omitted", actual)
			}
			if mode != "scroll" {
				action := wire["action"].(map[string]any)
				text, present := action["text"]
				wantMode := "append"
				if mode == "replace" {
					wantMode = "replace"
				}
				if !present || text != "" || action["mode"] != wantMode {
					t.Fatal(action)
				}
			}
		})
	}
}

func reopenActAuthority(t *testing.T, a *Authority, p *rawActProvider) *Authority {
	t.Helper()
	root := a.Store.Root
	if err := a.Store.Close(); err != nil {
		t.Fatal(err)
	}
	return openActAuthority(t, root, p)
}

func openActAuthority(t *testing.T, root string, p *rawActProvider) *Authority {
	t.Helper()
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	fresh := New(db, ev, []providers.Provider{p})
	p.authority.Store(fresh)
	if err := fresh.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	return fresh
}
