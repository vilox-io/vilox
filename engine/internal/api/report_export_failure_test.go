package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/orchestrator"
)

func TestReportExportFinishFailurePreservesCleanupReceiptOverActualRPC(t *testing.T) {
	for _, published := range []bool{false, true} {
		name := "rejected before reservation"
		if published {
			name = "published ZIP"
		}
		t.Run(name, func(t *testing.T) {
			s, token := testAPI(t)
			s.Orchestrator = orchestrator.New(s.Store, nil, s.Auth, s.Evidence, nil, nil)
			if err := s.Store.Put(t.Context(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
				t.Fatal(err)
			}
			const runID = "run-export-finish-failure"
			if published {
				payload, err := json.Marshal(map[string]any{"workspaceId": "w", "run": contracts.Run{RunID: runID, WorkspaceID: "w", SealedAt: "2026-11-01T00:00:00Z"}})
				if err != nil {
					t.Fatal(err)
				}
				report := map[string]any{"workspaceId": "w", "manifestHash": digest.Hash(payload), "sealedPayloadBase64": base64.StdEncoding.EncodeToString(payload)}
				if err := s.Store.Put(t.Context(), "report", runID, "w", report); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.Store.DB.ExecContext(t.Context(), `CREATE TRIGGER reject_export_request_finish BEFORE UPDATE ON requests WHEN OLD.method='report.export' AND NEW.status='complete' BEGIN SELECT RAISE(ABORT,'injected export receipt persistence failure'); END;`); err != nil {
				t.Fatal(err)
			}
			id := client.RequestID()
			status, response := request(t, s, token, "report.export", "w", id, map[string]any{"runId": runID})
			if status != 503 || response.Error.Code != "MUTATION_RESULT_NOT_DURABLE" || response.Result != nil {
				t.Fatal("failed request persistence became export success", status, response)
			}
			raw, err := json.Marshal(response.Error.Data)
			if err != nil {
				t.Fatal(err)
			}
			var data struct {
				Export contracts.ExportFailureReceipt `json:"reportExport"`
			}
			if err := contracts.DecodeJSON(raw, &data); err != nil || data.Export.RunID != runID || data.Export.Retired == published || (data.Export.ArchiveID != "") != published {
				t.Fatal("actual RPC lost resource retirement identity", string(raw), err)
			}
			rows, err := s.Store.List(t.Context(), "report_archive", "w")
			wantRows := 0
			if published {
				wantRows = 1
			}
			if err != nil || len(rows) != wantRows {
				t.Fatal("cleanup receipt differs from actual resources", len(rows), err)
			}
			var requestState string
			if err := s.Store.DB.QueryRowContext(t.Context(), "SELECT status FROM requests WHERE id=?", id).Scan(&requestState); err != nil || requestState != "pending" {
				t.Fatal("uncommitted request falsely became complete", requestState, err)
			}
			if published {
				status, closed := request(t, s, token, "report.exportClose", "w", client.RequestID(), map[string]any{"archiveId": data.Export.ArchiveID})
				if status != 200 || closed.Error.Code != "" {
					t.Fatal("original resource cannot be closed", status, closed.Error)
				}
				rows, err = s.Store.List(t.Context(), "report_archive", "w")
				if err != nil || len(rows) != 0 {
					t.Fatal("original archive not retired", len(rows), err)
				}
			}
		})
	}
}

func TestReportExportRejectedBeforeResourceHasDurableNoResourceReceipt(t *testing.T) {
	s, token := testAPI(t)
	s.Orchestrator = orchestrator.New(s.Store, nil, s.Auth, s.Evidence, nil, nil)
	if err := s.Store.Put(t.Context(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	id := client.RequestID()
	for range 2 {
		status, response := request(t, s, token, "report.export", "w", id, map[string]any{"runId": "missing-run"})
		if status != 200 || response.Error.Code != "NOT_FOUND" {
			t.Fatal("missing report lost its original rejection", status, response.Error.Code)
		}
		data, err := json.Marshal(response.Error.Data)
		if err != nil {
			t.Fatal(err)
		}
		var receipt struct {
			Export contracts.ExportFailureReceipt `json:"reportExport"`
		}
		if err := contracts.DecodeJSON(data, &receipt); err != nil || receipt.Export.ArchiveID != "" || receipt.Export.RunID != "missing-run" || !receipt.Export.Retired {
			t.Fatal("rejected export fabricated a resource or lost its scope", string(data), err)
		}
	}
	rows, err := s.Store.List(t.Context(), "report_archive", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal("cached failure dispatched a report export", len(rows), err)
	}
}

func TestReportExportLostMutationReceiptRetainsOnlyOriginalCleanupIdentity(t *testing.T) {
	s, _ := testAPI(t)
	receipt := contracts.ExportFailureReceipt{ArchiveID: "archive-original", RunID: "run-original", Retired: false}
	operation := s.response(nil, &evidence.ExportFailure{Receipt: receipt, Cause: errors.New("private-export-failure-details")})
	for _, operation := range []contracts.APIResponse{
		operation,
		{Result: contracts.ReportArchive{ArchiveID: receipt.ArchiveID, RunID: receipt.RunID, FileName: "private-file-name", Sha256: strings.Repeat("a", 64)}},
	} {
		writer := httptest.NewRecorder()
		s.writeMutationFailure(writer, operation, "MUTATION_RESULT_NOT_DURABLE")
		if writer.Code != 503 {
			t.Fatal("request persistence failure became success", writer.Code)
		}
		body := writer.Body.Bytes()
		if strings.Contains(string(body), "private-export-failure-details") || strings.Contains(string(body), "private-file-name") {
			t.Fatal("cleanup receipt leaked uncommitted result or private failure details")
		}
		var reply struct {
			Error struct {
				Code string `json:"code"`
				Data struct {
					Export contracts.ExportFailureReceipt `json:"reportExport"`
				} `json:"data"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &reply); err != nil || reply.Error.Code != "MUTATION_RESULT_NOT_DURABLE" || reply.Error.Data.Export != receipt {
			t.Fatal("lost request receipt discarded or changed cleanup ownership", string(body), err)
		}
	}
}
