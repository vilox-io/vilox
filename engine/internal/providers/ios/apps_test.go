package ios

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/providers"
)

func TestAppPhysicalInventoryPinsCoreDeviceWithoutRunner(t *testing.T) {
	f := physicalProcessTestFixture(t)
	apps, err := f.p.Apps(context.Background(), physicalProcessTestDevice())
	if err != nil || !apps.Complete || len(apps.Apps) != 1 || apps.Apps[0].AppID != runnerBundleID {
		t.Fatal(apps, err)
	}
	doc := f.docs["apps"]
	doc["result"].(map[string]any)["deviceIdentifier"] = "different-device"
	f.write(t, "apps", doc)
	if _, err := f.p.Apps(context.Background(), physicalProcessTestDevice()); err == nil {
		t.Fatal("inventory accepted another CoreDevice")
	}
	raw, _ := os.ReadFile(filepath.Join(f.root, "physical-commands"))
	if strings.Contains(string(raw), "process launch") || strings.Contains(string(raw), "simctl") {
		t.Fatal("inventory started executor", string(raw))
	}
}

func TestAppUnsupportedScopedActionsRejectBeforeAnyTool(t *testing.T) {
	p := New("/missing-tool", nil)
	for _, r := range []providers.AppRequest{
		{Action: "open-url", AppID: "example.app", URL: "example://route"},
	} {
		_, err := p.ExecuteApp(context.Background(), physicalProcessTestDevice(), r, appCommandsTest{})
		var rejected *providers.AppRejected
		if !errors.As(err, &rejected) {
			t.Fatal("unsupported capability entered dispatch", r, err)
		}
	}
}

func TestAppSimulatorLaunchUsesDirectOfficialToolAndChecksReceipt(t *testing.T) {
	root := t.TempDir()
	tool := simulatorTool(t, root)
	// Keep the normal inventory branch but replace this isolated fixture's
	// mutations with an App launch receipt. No registry/native executor exists.
	raw, err := os.ReadFile(tool)
	if err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(string(raw), " *) exit 3 ;;", ` "simctl launch") [ "$3" = '`+simulatorID+`' ] && [ "$4" = example.app ] || exit 2; cat launch.txt ;;
 *) exit 3 ;;`, 1)
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := New(tool, nil)
	for _, good := range []bool{true, false} {
		output := "example.app: 1234\n"
		if !good {
			output = "Error: failed to launch application\n"
		}
		if err := os.WriteFile(filepath.Join(root, "launch.txt"), []byte(output), 0600); err != nil {
			t.Fatal(err)
		}
		proof, err := p.ExecuteApp(context.Background(), simDevice(), providers.AppRequest{Action: "launch", AppID: "example.app"}, appCommandsTest{})
		if good && (err != nil || proof == "") || !good && err == nil {
			t.Fatal(good, proof, err)
		}
	}
	raw, _ = os.ReadFile(filepath.Join(root, "commands"))
	if strings.Count(string(raw), "simctl launch ") != 2 || strings.Contains(string(raw), "spawn") {
		t.Fatal(string(raw))
	}
}

// Actual official-tool fixtures remain real child processes. This small recorder
// is only for adapter tests; production mutations always use appsource.
type appCommandsTest struct{}

func (appCommandsTest) Run(ctx context.Context, c providers.Command) ([]byte, error) {
	return providers.Run(ctx, c)
}
func (appCommandsTest) RunFile(ctx context.Context, c providers.Command, path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c.Stdin = raw
	return providers.Run(ctx, c)
}
func (appCommandsTest) Transaction(string, map[string]string) error { return nil }

func TestAppPhysicalTerminateUsesCurrentInventoryAndConfirmsExit(t *testing.T) {
	for _, scenario := range []string{"running", "absent", "bad-receipt", "still-running", "different-app", "ambiguous-main"} {
		t.Run(scenario, func(t *testing.T) {
			f := physicalProcessTestFixture(t)
			f.docs["apps"]["result"].(map[string]any)["apps"] = []physicalApp{{ID: "example.app", URL: "file://" + physicalBundle}}
			f.write(t, "apps", f.docs["apps"])
			f.allowTermination(t, 77)
			if scenario == "absent" {
				f.absent(t)
			}
			if scenario == "different-app" {
				f.docs["apps"]["result"].(map[string]any)["apps"] = []physicalApp{{ID: "example.app", URL: "file:///other/App.app"}}
				f.write(t, "apps", f.docs["apps"])
			}
			if scenario == "ambiguous-main" {
				f.docs["processes"]["result"].(map[string]any)["runningProcesses"] = []physicalProcess{{PID: 77, Executable: "file://" + physicalExecutable}, {PID: 88, Executable: "file://" + physicalBundle + "/Another"}}
				f.write(t, "processes", f.docs["processes"])
			}
			if scenario == "bad-receipt" {
				f.write(t, "termination", map[string]any{"info": map[string]any{"outcome": "failed"}})
			}
			if scenario != "still-running" {
				f.write(t, "processes-after-terminate", map[string]any{"info": map[string]any{"outcome": "success"}, "result": map[string]any{"deviceIdentifier": physicalCoreID, "runningProcesses": []physicalProcess{{PID: 1, Executable: "file:///sbin/launchd"}}}})
			}
			proof, err := f.p.ExecuteApp(context.Background(), physicalProcessTestDevice(), providers.AppRequest{Action: "terminate", AppID: "example.app"}, appCommandsTest{})
			if scenario == "bad-receipt" || scenario == "still-running" || scenario == "ambiguous-main" {
				if err == nil || proof != "" {
					t.Fatal("unconfirmed app closure accepted", proof, err)
				}
			} else if err != nil || proof == "" {
				t.Fatal(proof, err)
			}
			if scenario == "absent" || scenario == "different-app" || scenario == "ambiguous-main" {
				assertPhysicalInspectionOnly(t, f)
			} else {
				assertPhysicalTermination(t, f, 77, 1)
			}
		})
	}
}
