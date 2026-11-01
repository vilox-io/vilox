package authority

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func assertActSQLHasNoRawCapture(t *testing.T, a *Authority) {
	t.Helper()
	rows, err := a.Store.DB.Query(`SELECT body FROM docs WHERE kind IN ('input','input_reconciliation','native_operation') UNION ALL SELECT body FROM events WHERE kind='input.reconciled'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var visit func(any)
	visit = func(value any) {
		switch value := value.(type) {
		case map[string]any:
			if after, ok := value["after"].(map[string]any); ok {
				for _, field := range []string{"screenshot", "treeDiff", "treeDiffTruncated"} {
					if _, present := after[field]; present {
						t.Fatalf("Act SQL bypassed formal Evidence with after.%s", field)
					}
				}
			}
			for _, nested := range value {
				visit(nested)
			}
		case []any:
			for _, nested := range value {
				visit(nested)
			}
		}
	}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var value any
		if err := contracts.DecodeJSON(raw, &value); err != nil {
			t.Fatal(err)
		}
		visit(value)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func actPNG(t *testing.T) []byte {
	t.Helper()
	var body bytes.Buffer
	if err := png.Encode(&body, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return body.Bytes()
}

func TestActCaptureQuotaFailureRetriesOnlyOriginalReadOnlyLedger(t *testing.T) {
	for _, mode := range []string{"success", "http-error", "running", "unknown", "different-effect", "different-source", "wrong-session", "metadata-only", "metadata-only-diff", "connection-changed", "connection-during-query", "session-changed", "released", "closing"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			a, p, hold := rawActFixture(t, func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActRequest) {
				_ = json.NewEncoder(w).Encode(rawActReply(q, "unknown", "INJECTION_UNCONFIRMED"))
			})
			params := rawActParams(30000)
			params["capture"] = "afterScreenshot"
			if mode == "metadata-only-diff" {
				params["capture"] = "afterTreeDiff"
			}
			input, _ := a.Input(ctx, "w", hold.HoldID, "", "quota-capture", "act", params, "")
			pngBytes := actPNG(t)
			p.query = func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActQuery) {
				if q.ActionID != input.InputID || q.SessionID != input.SessionID {
					t.Error("capture retry changed original ledger identity", q)
				}
				result := rawActReply(contracts.NativeActRequest{ActionID: q.ActionID, SessionID: q.SessionID}, "applied", "VERIFY_FAILED")
				result.After = contracts.NativeActAfter{CaptureSeq: "original-source", AppContext: inputScopePrimary, Screenshot: base64.StdEncoding.EncodeToString(pngBytes)}
				if mode == "metadata-only-diff" {
					result.After.Screenshot = ""
					result.After.TreeDiff = []contracts.NativeActDiffEntry{{Change: "changed", NodeRef: "private-diff"}}
				}
				status := "finished"
				if p.queries.Load() > 1 {
					switch mode {
					case "http-error":
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					case "running", "unknown":
						status, result = mode, contracts.NativeActResult{}
					case "different-effect":
						result.Effect = "not_applied"
					case "different-source":
						result.After.CaptureSeq = "another-source"
					case "wrong-session":
						result.SessionID = "another-session"
					case "metadata-only":
						result.After.Screenshot = ""
					case "metadata-only-diff":
						result.After.TreeDiff = nil
					case "connection-during-query":
						device := capturedDevice(t, a, ctx, hold.DeviceID)
						device.PlatformIdentityRef = "replacement"
						if err := a.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
							t.Error(err)
						}
					}
				}
				_ = json.NewEncoder(w).Encode(contracts.NativeActQueryResult{ActionID: q.ActionID, Status: status, Result: result})
			}
			var workspace contracts.Workspace
			_, _ = a.Store.Get(ctx, "workspace", "w", &workspace)
			workspace.Evidence = map[string]any{"maxBytes": "1048576"}
			if err := a.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
				t.Fatal(err)
			}
			_, release, err := a.Evidence.PutPinned(ctx, "w", "response_body", make([]byte, 1<<20))
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			proof, err := a.ReconcileInput(ctx, "w", hold.PrincipalID, input.InputID, 0)
			if err != nil || proof.Status != "resolved" || proof.Result == nil || proof.Result.Effect != "applied" || proof.Result.Failure != "VERIFY_FAILED" || proof.EvidenceFailure != "ACT_EVIDENCE_FAILED" || len(proof.EvidenceRefs) != 0 {
				t.Fatal("quota failure discarded effect or claimed capture", proof, err)
			}
			if device := capturedDevice(t, a, ctx, hold.DeviceID); device.Fenced || device.ActiveInputID != "" {
				t.Fatal("capture quota failure retained an otherwise resolved fence", device)
			}
			var capture actEvidenceRecord
			if _, err := a.Store.Get(ctx, "input_act_evidence", input.InputID, &capture); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("failed Put invented capture references", capture, err)
			}
			workspace.Evidence["maxBytes"] = "2097152"
			if err := a.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "connection-changed", "session-changed":
				device := capturedDevice(t, a, ctx, hold.DeviceID)
				if mode == "connection-changed" {
					device.PlatformIdentityRef = "replacement"
				} else {
					device.SessionID = "replacement-session"
				}
				if err := a.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
					t.Fatal(err)
				}
			case "released":
				hold.State = "released"
				if err := a.Store.Put(ctx, "hold", hold.HoldID, "w", hold); err != nil {
					t.Fatal(err)
				}
			case "closing":
				device := capturedDevice(t, a, ctx, hold.DeviceID)
				lock := a.lane(hold.DeviceID)
				lock.Lock()
				_, err := a.beginStopLocked(ctx, "w", device)
				lock.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
			var proofBefore json.RawMessage
			_, _ = a.Store.Get(ctx, "input_reconciliation", input.InputID, &proofBefore)
			again, err := a.ReconcileInput(ctx, "w", hold.PrincipalID, input.InputID, 0)
			if err != nil || again.Status != "resolved" || !reflect.DeepEqual(again.Result, proof.Result) || p.requests.Load() != 1 {
				t.Fatal("read-only retry erased or replayed the action", again, err)
			}
			if mode == "success" {
				if again.EvidenceFailure != "" || len(again.EvidenceRefs) != 1 || p.queries.Load() != 2 {
					t.Fatal("original capture was not republished", again)
				}
				body, _, done, err := a.Evidence.ReadModelOwned(ctx, again.EvidenceRefs[0], "w")
				if err != nil || !bytes.Equal(body, pngBytes) {
					t.Fatal(err)
				}
				done()
			} else {
				if again.EvidenceFailure != "ACT_EVIDENCE_FAILED" || len(again.EvidenceRefs) != 0 {
					t.Fatal("missing wire capture falsely cleared evidence failure", again)
				}
				var after json.RawMessage
				_, _ = a.Store.Get(ctx, "input_reconciliation", input.InputID, &after)
				if !bytes.Equal(proofBefore, after) {
					t.Fatal("failed capture retry rewrote the committed proof")
				}
			}
			if mode == "connection-changed" || mode == "session-changed" || mode == "released" || mode == "closing" {
				if p.queries.Load() != 1 {
					t.Fatal("capture retry entered another or closed native generation")
				}
			}
			assertActSQLHasNoRawCapture(t, a)
		})
	}
}

func TestActCaptureProjectionPreservesHistoricalUnknownAndRejectsUnhashedProof(t *testing.T) {
	for _, mode := range []string{"historical-raw", "unhashed-proof"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			a, p, hold := rawActFixture(t, func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActRequest) {
				_ = json.NewEncoder(w).Encode(rawActReply(q, "unknown", "INJECTION_UNCONFIRMED"))
			})
			params := rawActParams(30000)
			params["capture"] = "afterScreenshot"
			input, _ := a.Input(ctx, "w", hold.HoldID, "", "historical-input", "act", params, "")
			encoded := base64.StdEncoding.EncodeToString(actPNG(t))
			if mode == "historical-raw" {
				input.Execution.Act.After = contracts.NativeActAfter{Screenshot: encoded, CaptureSeq: "historical-source", AppContext: inputScopePrimary}
				if err := a.Store.Put(ctx, "input", input.InputID, "w", input); err != nil {
					t.Fatal(err)
				}
			}
			var original json.RawMessage
			_, _ = a.Store.Get(ctx, "input", input.InputID, &original)
			if err := a.Store.Put(ctx, "report", "historical-seal", "w", original); err != nil {
				t.Fatal(err)
			}
			if mode == "unhashed-proof" {
				if err := a.Store.Put(ctx, "input_reconciliation", input.InputID, "w", map[string]any{"original": input, "proof": contracts.InputReconciliation{InputID: input.InputID, Status: "unknown"}}); err != nil {
					t.Fatal(err)
				}
			}
			p.query = func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActQuery) {
				result := rawActReply(contracts.NativeActRequest{ActionID: q.ActionID, SessionID: q.SessionID}, "applied", "")
				result.After = contracts.NativeActAfter{Screenshot: encoded, CaptureSeq: "terminal-source", AppContext: inputScopePrimary}
				_ = json.NewEncoder(w).Encode(contracts.NativeActQueryResult{ActionID: q.ActionID, Status: "finished", Result: result})
			}
			proof, err := a.ReconcileInput(ctx, "w", hold.PrincipalID, input.InputID, 0)
			if mode == "unhashed-proof" {
				if err == nil || err.Error() != "INPUT_RECONCILIATION_ORIGINAL_UNVERIFIABLE" || p.queries.Load() != 0 {
					t.Fatal("unhashed history gained authority", proof, err)
				}
			} else {
				if err != nil || proof.Status != "resolved" || proof.EvidenceFailure != "" || len(proof.EvidenceRefs) != 1 {
					t.Fatal(proof, err)
				}
				var raw json.RawMessage
				_, _ = a.Store.Get(ctx, "input_reconciliation", input.InputID, &raw)
				var record actReconciliationRecord
				if err := contracts.DecodeJSON(raw, &record); err != nil {
					t.Fatal(err)
				}
				hash, _ := actOriginalHash(input)
				if record.OriginalHash != hash || bytes.Contains(raw, []byte(encoded)) || bytes.Contains(raw, []byte(`"original":`)) || record.Query.Result.After.TreeDiff != nil {
					t.Fatal("new proof duplicated historical capture or lost its exact hash", string(raw))
				}
			}
			for _, object := range []struct{ kind, id string }{{"input", input.InputID}, {"report", "historical-seal"}} {
				var raw json.RawMessage
				if _, err := a.Store.Get(ctx, object.kind, object.id, &raw); err != nil || !bytes.Equal(raw, original) {
					t.Fatal("capture cleanup rewrote immutable history", object, err)
				}
			}
		})
	}
}

func TestActCaptureCommitFailuresKeepProofAndReferencesSeparate(t *testing.T) {
	for _, stage := range []string{"proof", "evidence", "references", "proof-references", "proof-references-expired"} {
		t.Run(stage, func(t *testing.T) {
			ctx := context.Background()
			a, p, hold := rawActFixture(t, func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActRequest) {
				_ = json.NewEncoder(w).Encode(rawActReply(q, "unknown", "INJECTION_UNCONFIRMED"))
			})
			params := rawActParams(30000)
			params["capture"] = "afterScreenshot"
			input, _ := a.Input(ctx, "w", hold.HoldID, "", "commit-capture", "act", params, "")
			pngBytes := actPNG(t)
			p.query = func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActQuery) {
				result := rawActReply(contracts.NativeActRequest{ActionID: q.ActionID, SessionID: q.SessionID}, "applied", "VERIFY_FAILED")
				result.After = contracts.NativeActAfter{CaptureSeq: "commit-source", AppContext: inputScopePrimary, Screenshot: base64.StdEncoding.EncodeToString(pngBytes)}
				_ = json.NewEncoder(w).Encode(contracts.NativeActQueryResult{ActionID: q.ActionID, Status: "finished", Result: result})
			}
			triggers := map[string]string{
				"proof":                    `BEFORE INSERT ON events WHEN NEW.kind='input.reconciled'`,
				"evidence":                 `BEFORE INSERT ON events WHEN NEW.kind='evidence.updated'`,
				"references":               `BEFORE INSERT ON docs WHEN NEW.kind='input_act_evidence'`,
				"proof-references":         `BEFORE UPDATE ON docs WHEN NEW.kind='input_reconciliation'`,
				"proof-references-expired": `BEFORE UPDATE ON docs WHEN NEW.kind='input_reconciliation'`,
			}
			if _, err := a.Store.DB.Exec(`CREATE TRIGGER reject_act_capture ` + triggers[stage] + ` BEGIN SELECT RAISE(ABORT,'capture commit unavailable'); END;`); err != nil {
				t.Fatal(err)
			}
			proof, err := a.ReconcileInput(ctx, "w", hold.PrincipalID, input.InputID, 0)
			referencesCommitted := stage == "proof-references" || stage == "proof-references-expired"
			if (stage == "proof" || referencesCommitted) != (err != nil) {
				t.Fatal(stage, proof, err)
			}
			var record actReconciliationRecord
			_, readErr := a.Store.Get(ctx, "input_reconciliation", input.InputID, &record)
			device := capturedDevice(t, a, ctx, hold.DeviceID)
			if stage == "proof" {
				if !errors.Is(readErr, store.ErrNotFound) || !device.Fenced {
					t.Fatal("failed effect proof released isolation", record, device, readErr)
				}
			} else if readErr != nil || record.Proof.Status != "resolved" || record.Proof.Result.Effect != "applied" || record.Proof.EvidenceFailure != "ACT_EVIDENCE_FAILED" || len(record.Proof.EvidenceRefs) != 0 || device.Fenced {
				t.Fatal("capture failure corrupted durable effect/reference state", record, device, readErr)
			}
			var capture actEvidenceRecord
			_, captureErr := a.Store.Get(ctx, "input_act_evidence", input.InputID, &capture)
			if referencesCommitted {
				if captureErr != nil || len(capture.EvidenceRefs) != 1 {
					t.Fatal(capture, captureErr)
				}
			} else if !errors.Is(captureErr, store.ErrNotFound) {
				t.Fatal("failed transaction invented capture refs", capture, captureErr)
			}
			assertActSQLHasNoRawCapture(t, a)
			if _, err := a.Store.DB.Exec(`DROP TRIGGER reject_act_capture`); err != nil {
				t.Fatal(err)
			}
			root := a.Store.Root
			if a.Store.DispatchError() == nil {
				t.Fatal("injected transaction failure did not quarantine storage")
			}
			// Close reports the injected write failure; reopen the exact file
			// after removing that fixture fault, as a fresh Engine would.
			_ = a.Store.Close()
			a = openActAuthority(t, root, p)
			if stage == "proof-references-expired" {
				var item contracts.EvidenceItem
				if _, err := a.Store.Get(ctx, "evidence", capture.EvidenceRefs[0], &item); err != nil {
					t.Fatal(err)
				}
				item.Availability = "expired"
				if err := a.Store.Put(ctx, "evidence", item.EvidenceID, "w", item); err != nil {
					t.Fatal(err)
				}
			}
			again, err := a.ReconcileInput(ctx, "w", hold.PrincipalID, input.InputID, 0)
			if stage == "proof-references-expired" {
				if err != nil || again.Status != "resolved" || again.EvidenceFailure != "ACT_EVIDENCE_FAILED" || len(again.EvidenceRefs) != 0 || p.requests.Load() != 1 || p.queries.Load() != 2 {
					t.Fatal("expired reference falsely restored capture", again, err)
				}
				return
			}
			if err != nil || again.Status != "resolved" || again.EvidenceFailure != "" || len(again.EvidenceRefs) != 1 || p.requests.Load() != 1 || p.queries.Load() != 2 {
				t.Fatal("recovery did not reread only the original action", again, err)
			}
			assertActSQLHasNoRawCapture(t, a)
		})
	}
}

func TestActReconciliationGuardsDeviceAndOriginalAtActualCommitWithoutRelease(t *testing.T) {
	for _, changed := range []string{"device", "input"} {
		t.Run(changed, func(t *testing.T) {
			ctx := context.Background()
			a, p, hold := rawActFixture(t, func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActRequest) {
				_ = json.NewEncoder(w).Encode(rawActReply(q, "unknown", "INJECTION_UNCONFIRMED"))
			})
			input, _ := a.Input(ctx, "w", hold.HoldID, "", "late-cas", "act", rawActParams(30000), "")
			device := capturedDevice(t, a, ctx, hold.DeviceID)
			device.ActiveInputID = ""
			if err := a.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
				t.Fatal(err)
			}
			p.query = func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActQuery) {
				_ = json.NewEncoder(w).Encode(contracts.NativeActQueryResult{ActionID: q.ActionID, Status: "finished", Result: rawActReply(contracts.NativeActRequest{ActionID: q.ActionID, SessionID: q.SessionID}, "applied", "")})
			}
			// The real SQL revision changes after Authority has read it, after
			// the proof INSERT, and before the same transaction checks guards.
			// This deliberately takes the !mayRelease path: no device write
			// would incidentally supply its missing CAS.
			if _, err := a.Store.DB.Exec(`CREATE TRIGGER late_reconciliation_revision AFTER INSERT ON docs WHEN NEW.kind='input_reconciliation' BEGIN UPDATE docs SET revision=revision+1 WHERE kind='` + changed + `'; END;`); err != nil {
				t.Fatal(err)
			}
			proof, err := a.ReconcileInput(ctx, "w", hold.PrincipalID, input.InputID, 0)
			if !errors.Is(err, store.ErrConflict) || p.queries.Load() != 1 || p.requests.Load() != 1 {
				t.Fatal("late generation/original change published a stale proof", proof, err)
			}
			var persisted actReconciliationRecord
			if _, err := a.Store.Get(ctx, "input_reconciliation", input.InputID, &persisted); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("conflicting proof INSERT escaped its transaction", persisted, err)
			}
			if current := capturedDevice(t, a, ctx, hold.DeviceID); !current.Fenced {
				t.Fatal("conflicting proof released input fence", current)
			}
		})
	}
}
