package android

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"dev.vilox/engine/internal/providers"
)

func TestAppInventoryIncludesPlatformPackageAndRejectsDiagnostics(t *testing.T) {
	apps, err := parseApps([]byte("package:example.app\npackage:android\npackage:com.android.settings\n"))
	if err != nil || len(apps) != 3 || apps[0].AppID != "android" {
		t.Fatal(apps, err)
	}
	for _, raw := range []string{"", "package:example.app\npackage:example.app", "Error: permission denied", "package:example.app\ntruncated"} {
		if _, err := parseApps([]byte(raw)); err == nil {
			t.Fatal("unconfirmed inventory accepted", raw)
		}
	}
}

func TestAppManagementUsesVerifiedTransportWithoutNativeExecutor(t *testing.T) {
	for _, action := range []string{"launch", "terminate", "uninstall"} {
		t.Run(action, func(t *testing.T) {
			tool, commands, effects := lifecycleTool(t, "healthy")
			proof, err := New(tool, nil).ExecuteApp(context.Background(), lifecycleDevice(), providers.AppRequest{Action: action, AppID: "dev.vilox.fixture"}, appCommandsTest{})
			if err != nil || proof == "" {
				t.Fatal(proof, err)
			}
			raw, _ := os.ReadFile(commands)
			if strings.Contains(string(raw), "-s ") || !strings.Contains(string(raw), "'--user' 'current'") {
				t.Fatal("unbound management", string(raw))
			}
			raw, _ = os.ReadFile(effects)
			if strings.Count(string(raw), "\n") != 1 {
				t.Fatal("wrong number of mutations", string(raw))
			}
		})
	}
	tool, _, effects := lifecycleTool(t, "wrong hardware")
	_, err := New(tool, nil).ExecuteApp(context.Background(), lifecycleDevice(), providers.AppRequest{Action: "launch", AppID: "dev.vilox.fixture"}, appCommandsTest{})
	var rejected *providers.AppRejected
	if !errors.As(err, &rejected) {
		t.Fatal("identity failure lost predispatch boundary", err)
	}
	if raw, _ := os.ReadFile(effects); len(raw) != 0 {
		t.Fatal("wrong hardware mutated")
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
