package api

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNetworkApplyKeepsReceiptAcrossFinalStoreAndRequestStoreFailures(t *testing.T) {
	for _, failRequest := range []bool{false, true} {
		t.Run(fmt.Sprintf("request-store-fails-%v", failRequest), func(t *testing.T) {
			s, token := testAPI(t)
			ctx := context.Background()
			if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
				t.Fatal(err)
			}
			e, err := evidence.New(s.Store, s.Privacy)
			if err != nil {
				t.Fatal(err)
			}
			s.Net = netplane.New(s.Store, e, s.Privacy)
			t.Cleanup(func() { s.Net.Close() })
			session, err := s.Net.Open(ctx, netplane.Session{WorkspaceID: "w", DeviceID: "device", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1", Rules: []netplane.Rule{}})
			if err != nil {
				t.Fatal(err)
			}
			newRequestID := func() string { return fmt.Sprintf("%d:%s", time.Now().UnixMilli(), strings.Repeat("r", 16)) }
			status, reviewed := request(t, s, token, "network.review", "w", newRequestID(), map[string]any{"rules": []any{map[string]any{"id": "test", "action": "mock", "status": 200, "body": "new"}}})
			if status != 200 || reviewed.Error.Code != "" {
				t.Fatal(status, reviewed.Error)
			}
			reviewID := reviewed.Result.(map[string]any)["reviewId"]
			if _, err := s.Store.DB.ExecContext(ctx, `CREATE TRIGGER fail_mock_receipt BEFORE UPDATE ON docs WHEN NEW.kind='mock_set' BEGIN SELECT RAISE(ABORT,'receipt store unavailable'); END;`); err != nil {
				t.Fatal(err)
			}
			if failRequest {
				if _, err := s.Store.DB.ExecContext(ctx, `CREATE TRIGGER fail_apply_request BEFORE UPDATE ON requests WHEN NEW.method='network.apply' BEGIN SELECT RAISE(ABORT,'request store unavailable'); END;`); err != nil {
					t.Fatal(err)
				}
			}
			id := newRequestID()
			params := map[string]any{"reviewId": reviewID, "sessionIds": []string{session.SessionID}, "expectedGenerations": map[string]string{session.SessionID: session.Generation}}
			status, response := request(t, s, token, "network.apply", "w", id, params)
			failure := response.Error
			if failRequest {
				if status != 503 || failure.Code != "MUTATION_RESULT_NOT_DURABLE" {
					t.Fatal(status, failure)
				}
				operation := failure.Data.(map[string]any)["operationError"].(map[string]any)
				failure = contracts.APIError{Code: operation["code"].(string), Data: operation["data"]}
			} else if status != 200 {
				t.Fatal(status, response)
			}
			if failure.Code != "NETWORK_APPLY_RECEIPT_NOT_DURABLE" {
				t.Fatal("structured outcome lost", failure)
			}
			data := failure.Data.(map[string]any)
			receipt := data["receipt"].(map[string]any)
			rows := receipt["results"].([]any)
			var current netplane.Session
			if _, err := s.Store.Get(ctx, "network_session", session.SessionID, &current); err != nil {
				t.Fatal(err)
			}
			if data["receiptPersisted"] != false || receipt["mockSetId"] != current.MockSetID || receipt["state"] != "applied" || len(rows) != 1 || rows[0].(map[string]any)["bindingId"] != current.BindingID || current.Generation != "2" {
				t.Fatal("response does not retain the actual committed outcome", data, current)
			}
			_, readback := request(t, s, token, "request.status", "w", "", map[string]any{"method": "network.apply", "requestId": id})
			if readback.Error.Code != "" {
				t.Fatal(readback)
			}
			record := readback.Result.(map[string]any)
			if failRequest {
				if record["status"] != "pending" || record["result"] != nil {
					t.Fatal("unconfirmed request was falsely completed", record)
				}
			} else {
				stored := record["result"].(map[string]any)["error"].(map[string]any)
				if record["status"] != "complete" || stored["code"] != failure.Code || !reflect.DeepEqual(stored["data"], data) {
					t.Fatal("request readback lost the original error receipt", record)
				}
			}
			// Repeating the exact request only reads the old result or returns
			// pending. Neither storage failure is permission to reapply rules.
			request(t, s, token, "network.apply", "w", id, params)
			var after netplane.Session
			if _, err := s.Store.Get(ctx, "network_session", session.SessionID, &after); err != nil || !reflect.DeepEqual(after, current) {
				t.Fatal("request readback repeated the target edit", after, err)
			}
		})
	}
}

func TestMutationPersistenceFailureDoesNotCopyCredentialResult(t *testing.T) {
	s, _ := testAPI(t)
	w := httptest.NewRecorder()
	s.writeMutationFailure(w, contracts.APIResponse{Result: map[string]any{"token": "private-delegated-credential"}}, "MUTATION_RESULT_KEY_UNAVAILABLE")
	if w.Code != 503 || strings.Contains(w.Body.String(), "private-delegated-credential") || strings.Contains(w.Body.String(), "operationError") {
		t.Fatal("generic successful result was copied into a failure envelope", w.Body.String())
	}
}
