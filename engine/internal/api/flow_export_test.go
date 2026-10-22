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
	source := "case: Search\nrequires: {hit: network}\nnetwork: {scope: search}\nsteps:\n  - launch\n  - check: {id: hit, network: {rule: search-empty}}\n"
	draft, err := s.Orchestrator.SaveDraft(context.Background(), "w", "", "Search", source, "flow", nil, savedScopeRules(), nil)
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
