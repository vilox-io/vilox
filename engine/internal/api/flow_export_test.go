package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"path/filepath"
	"testing"
)

func TestCaseExportTSReturnsOneDownloadContainingSavedRules(t *testing.T) {
	s, token := mockDraftAPI(t)
	bootstrap, err := filepath.Abs("../../../worker/dist/runner.js")
	if err != nil {
		t.Fatal(err)
	}
	s.Orchestrator.Workers.Bootstrap = bootstrap
	source := "import {test,op} from '@vilox/test';test('Search',{requires:{hit:'network'},network:{scope:'search'}},async context=>{await context.app.launch();await op('check.network',{obligationId:'hit',rule:'search-empty'});});"
	draft, err := s.Orchestrator.SaveDraft(context.Background(), "w", "", "Search", source, "typescript", savedScopeRules(), nil)
	if err != nil {
		t.Fatal(err)
	}
	status, response := request(t, s, token, "case.exportTS", "w", "export-complete-case", map[string]any{"caseId": draft["caseId"], "expectedRevision": draft["revision"]})
	if status != 200 || response.Error.Code != "" {
		t.Fatal(status, response.Error)
	}
	result := response.Result.(map[string]any)
	if len(result) != 3 || result["fileName"] != "vilox-case.zip" || result["contentType"] != "application/zip" || result["source"] != nil || result["flow"] != nil {
		t.Fatal("API returned an incomplete or obsolete export contract", result)
	}
	raw, err := base64.StdEncoding.DecodeString(result["archiveBase64"].(string))
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.File) != 3 {
		t.Fatal("archive files missing")
	}
	rules, err := archive.Open("mock-scopes.json")
	if err != nil {
		t.Fatal(err)
	}
	defer rules.Close()
	body, err := io.ReadAll(rules)
	if err != nil {
		t.Fatal(err)
	}
	var scopes map[string]any
	if err = json.Unmarshal(body, &scopes); err != nil {
		t.Fatal(err)
	}
	jsonEqual(t, scopes, savedScopeRules())
}
