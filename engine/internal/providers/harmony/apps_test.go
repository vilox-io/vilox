package harmony

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/providers"
)

func TestAppInventoryRequiresAccountHeaderAndCompleteBundleRows(t *testing.T) {
	apps, err := parseApps([]byte("ID: 100:\n\torg.example.z\n\torg.example.a\n"))
	if err != nil || len(apps) != 2 || apps[0].AppID != "org.example.a" {
		t.Fatal(apps, err)
	}
	for _, raw := range []string{"", "error: command failed", "ID: 100:\norg.example.a", "ID: 100:\n\torg.example.a\nID: 101:\n\torg.example.b", "ID: 100:\n\torg.example.a\n\torg.example.a"} {
		if _, err := parseApps([]byte(raw)); err == nil {
			t.Fatal("invalid inventory accepted", raw)
		}
	}
}

func TestAppLaunchRequiresExplicitAbilityAndOneOwnedToolEffect(t *testing.T) {
	effects := filepath.Join(t.TempDir(), "effects")
	tool := fakeTool(t, "case \"$4\" in *\"'bm' 'get' '--udid'\"*) printf '%s\\n' '"+testUDID+"';; *\"'aa' 'start'\"*) printf '%s\\n' \"$4\" >> '"+effects+"'; printf 'start ability successfully.\\n';; *) exit 9;; esac\n")
	p := New(tool, nil)
	d := ownedPreparation().BaseDevice
	r := providers.AppRequest{Action: "launch", AppID: "example.app"}
	_, err := p.ExecuteApp(context.Background(), d, r, appCommandsTest{})
	var rejected *providers.AppRejected
	if !errors.As(err, &rejected) {
		t.Fatal("missing module guessed", err)
	}
	if _, err := os.Stat(effects); !os.IsNotExist(err) {
		t.Fatal("invalid request dispatched")
	}
	r.Ability, r.Module = "EntryAbility", "entry"
	proof, err := p.ExecuteApp(context.Background(), d, r, appCommandsTest{})
	if err != nil || proof == "" {
		t.Fatal(proof, err)
	}
	raw, _ := os.ReadFile(effects)
	if strings.Count(string(raw), "\n") != 1 || !strings.Contains(string(raw), "'-b' 'example.app' '-a' 'EntryAbility' '-m' 'entry'") {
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
