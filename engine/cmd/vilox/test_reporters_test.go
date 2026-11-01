package main

import (
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"testing"
	"time"

	productcli "dev.vilox/engine/internal/cli"
	"dev.vilox/engine/internal/contracts"
)

func TestProductReportersExportRealSealedRunJUnitHTMLAndTrace(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	workspace := h.workspace(t, "reporter artifacts")
	source := `import {test} from '@vilox/test';test('not applicable',{platforms:['ios'],requires:{}},async()=>{});`
	if err := os.WriteFile(filepath.Join(h.root, "reporter.vilox.ts"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	raw, err := productcli.StartTest(ctx, h.cli, workspace, productcli.TestOptions{Files: []string{"reporter.vilox.ts"}, Devices: []string{"fake-device-1"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err = waitForRun(ctx, h.cli, workspace, raw)
	if err != nil {
		t.Fatal(err)
	}
	var run contracts.Run
	if err := contracts.DecodeJSON(raw, &run); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "artifacts")
	paths, err := writeTestReporters(ctx, h.cli, workspace, run.RunID, []string{"junit", "html", "trace"}, directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"junit", "html", "trace"} {
		if info, err := os.Stat(paths[kind]); err != nil || info.Size() == 0 {
			t.Fatal(kind, paths, err)
		}
	}
	var suite struct {
		Tests   int `xml:"tests,attr"`
		Errors  int `xml:"errors,attr"`
		Skipped int `xml:"skipped,attr"`
	}
	junit, err := os.ReadFile(paths["junit"])
	if err != nil || xml.Unmarshal(junit, &suite) != nil || suite.Skipped != 1 || suite.Errors != 1 {
		t.Fatal("unsupported platform appeared green", string(junit), err)
	}
	if _, err := os.Stat(filepath.Join(directory, "html", "report.json")); err != nil {
		t.Fatal("HTML missing exact original report", err)
	}
	leases := rpcValue[map[string]any](t, h.cli, "run.details", workspace, map[string]any{"runId": run.RunID})
	if leases["run"] == nil {
		t.Fatal(leases)
	}
	if _, err := writeTestReporters(ctx, h.cli, workspace, run.RunID, []string{"junit"}, directory); err == nil {
		t.Fatal("overwrote report artifact")
	}
}
