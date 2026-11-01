package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	productcli "dev.vilox/engine/internal/cli"
	"dev.vilox/engine/internal/contracts"
)

func TestCLIProductProcessHelper(t *testing.T) {
	raw := os.Getenv("VILOX_PRODUCT_CLI_ARGS")
	if raw == "" {
		return
	}
	var args []string
	if json.Unmarshal([]byte(raw), &args) != nil {
		os.Exit(70)
	}
	os.Args = append([]string{"vilox"}, args...)
	os.Exit(run())
}
func TestCLIProductEntrancesAndJSONInRealProcess(t *testing.T) {
	for _, tc := range []struct {
		args       []string
		code       int
		jsonOutput bool
	}{
		{[]string{"version", "--json"}, 0, true},
		{[]string{"help", "test"}, 0, false},
		{[]string{"test", "--workspace", "explicit", "--debug"}, 64, false},
		{[]string{"test", "--workspace", "explicit", "--watch"}, 64, false},
		{[]string{"manual", "open", "--device", "fake"}, 64, false},
		{[]string{"run", "start", "--definition-hash", "hash", "--device-ids", "[]"}, 64, false},
		{[]string{"device", "list"}, 64, false},
		{[]string{"network", "open"}, 64, false},
		{[]string{"record", "--device", "fake"}, 64, false},
		{[]string{"inspect", "--device", "fake"}, 64, false},
		{[]string{"net", "replay"}, 64, false},
		{[]string{"net", "recording", "export", "--workspace", "explicit", "--recording-id", "fixture"}, 64, false},
		{[]string{"migrate", "gradation-air"}, 64, false},
	} {
		t.Run(strings.Join(tc.args, "_"), func(t *testing.T) {
			args := append([]string{"--state", t.TempDir()}, tc.args...)
			raw, _ := json.Marshal(args)
			cmd := exec.Command(os.Args[0], "-test.run=^TestCLIProductProcessHelper$")
			cmd.Env = append(os.Environ(), "VILOX_PRODUCT_CLI_ARGS="+string(raw))
			out, err := cmd.CombinedOutput()
			code := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				code = exit.ExitCode()
			}
			if code != tc.code {
				t.Fatal(code, string(out))
			}
			if tc.jsonOutput && !json.Valid(out) {
				t.Fatal(string(out))
			}
			if tc.args[0] == "help" && (!strings.Contains(string(out), "vilox test [files]") || strings.Contains(string(out), "vilox manual")) {
				t.Fatal(string(out))
			}
		})
	}
}
func TestCLIProductCollectFreezeShardAndRunOverRealEngineWorker(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	workspace := h.workspace(t, "product CLI shard")
	source := `import {test} from '@vilox/test';
 test('first',{platforms:['ios'],requires:{visible:'ui'}},async()=>{});
 test('second',{platforms:['ios'],requires:{visible:'ui'}},async()=>{});`
	if err := os.WriteFile(filepath.Join(h.root, "product.vilox.ts"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.root, "vilox.config.ts"), []byte(`export default {projects:[{name:'android',platform:'android',deviceIds:['fake-device-1']}]};`), 0600); err != nil {
		t.Fatal(err)
	}
	options, err := productcli.ParseTest([]string{"product.vilox.ts", "--project", "android", "--shard", "2/2"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	raw, err := productcli.StartTest(ctx, h.cli, workspace, options)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = waitForRun(ctx, h.cli, workspace, raw)
	if err != nil {
		t.Fatal(string(raw), err)
	}
	var run contracts.Run
	if json.Unmarshal(raw, &run) != nil || run.RunID == "" || run.SealedAt == "" || run.Verdict.ExitCode != 3 {
		t.Fatal(string(raw))
	}
	details := rpcValue[map[string]any](t, h.cli, "run.details", workspace, map[string]any{"runId": run.RunID})
	matrix := details["matrix"].([]any)
	if len(matrix) != 1 || matrix[0].(map[string]any)["title"] != "second" || matrix[0].(map[string]any)["status"] != "skip" {
		t.Fatal(details)
	}

	opened := false
	path, err := openTrace(ctx, h.cli, workspace, run.RunID, func(_ context.Context, path string) error {
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !strings.Contains(string(raw), "report-data") {
			t.Fatal("exported trace lacks its actual report payload")
		}
		opened = true
		return nil
	})
	if err != nil || !opened {
		t.Fatal(path, err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(path)) })
	archives, err := h.db.List(ctx, "report_archive", workspace)
	if err != nil || len(archives) != 0 {
		t.Fatal("trace download retained archive resources", archives, err)
	}
	// This fixture intentionally proves collection, immutable selection and real
	// run reduction. An iOS-only case on Android makes no native-success claim.
}
