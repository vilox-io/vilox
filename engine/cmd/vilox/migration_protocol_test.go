package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	productcli "dev.vilox/engine/internal/cli"
	"dev.vilox/engine/internal/cli/gradationair"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

func TestASTImportedTypeScriptCollectsFreezesAndExecutesWithoutPythonRuntime(t *testing.T) {
	for _, review := range []bool{false, true} {
		t.Run(map[bool]string{false: "supported", true: "review gate"}[review], func(t *testing.T) {
			h := newBlackBoxHostWithProvider(t, 0, func(provider *testdevice.Multi) providers.Provider { return &migrationResourceIDProvider{provider} })
			workspace := h.workspace(t, "migration real Worker")
			source := "def test_imported():\n    pytest.driver.launch_app()\n    assert helper.find('tv.danmaku.bili:id/greeting').text == '你好，林同学'\n"
			if review {
				source = "def test_imported():\n    time.sleep(3)\n    pytest.driver.launch_app()\n"
			}
			path := filepath.Join(t.TempDir(), "test_android.py")
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			output := filepath.Join(h.root, "imported")
			report, err := gradationair.Convert(context.Background(), gradationair.Options{Sources: []string{path}, Destination: output})
			if err != nil || report.ReviewRequired != review {
				t.Fatal(report, err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			raw, err := productcli.StartTest(ctx, h.cli, workspace, productcli.TestOptions{Files: []string{filepath.Join("imported", report.Files[0].Output)}, Devices: []string{"fake-device-1"}})
			if err != nil {
				t.Fatal(err)
			}
			raw, err = waitForRun(ctx, h.cli, workspace, raw)
			if err != nil {
				t.Fatal(err)
			}
			var run contracts.Run
			if contracts.DecodeJSON(raw, &run) != nil {
				t.Fatal(string(raw))
			}
			exit, err := runVerdictExit(ctx, h.cli, workspace, run)
			if err != nil {
				t.Fatal(err)
			}
			if !review && exit != 0 {
				report := rpcValue[contracts.RunReport](t, h.cli, "report.get", workspace, map[string]any{"runId": run.RunID})
				details, _ := json.Marshal(report.Attempts)
				t.Fatal(string(raw), string(details))
			}
			if review && exit != 64 {
				t.Fatal("review gate did not produce explicit author failure", exit, string(raw))
			}
			if review {
				report := rpcValue[contracts.RunReport](t, h.cli, "report.get", workspace, map[string]any{"runId": run.RunID})
				if len(report.NativeInputs) > 0 {
					t.Fatal("unreviewed imported body dispatched", report.NativeInputs)
				}
			}
		})
	}
}

// The import uses a real legacy Android resource identifier. Give this isolated
// device that identifier in both independent observation bookends.
type migrationResourceIDProvider struct{ providers.Provider }

func (p *migrationResourceIDProvider) Observe(ctx context.Context, device contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	raw, err := p.Provider.Observe(ctx, device, projection, options)
	if err != nil {
		return raw, err
	}
	for i := range raw.Tree {
		if raw.Tree[i].ID == "greeting" {
			raw.Tree[i].ID = "tv.danmaku.bili:id/greeting"
		}
	}
	var capture map[string]any
	if err = json.Unmarshal(raw.Capture, &capture); err != nil {
		return raw, err
	}
	if _, ok := capture["peerTree"]; ok {
		capture["peerTree"] = raw.Tree
		raw.Capture, err = json.Marshal(capture)
	}
	return raw, err
}

func (p *migrationResourceIDProvider) ObserveCandidate(ctx context.Context, device contracts.Device, options providers.CaptureOptions) (contracts.NativeCandidate, error) {
	candidate, err := p.Provider.ObserveCandidate(ctx, device, options)
	for i := range candidate.Tree {
		if candidate.Tree[i].ID == "greeting" {
			candidate.Tree[i].ID = "tv.danmaku.bili:id/greeting"
		}
	}
	return candidate, err
}
