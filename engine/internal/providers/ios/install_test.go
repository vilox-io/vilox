package ios

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/providers"
)

// Shape taken from devicectl 642.16's actual native install result. The tool
// below is a child-process fixture, not Apple or physical-device acceptance.
func physicalInstallReceipt() map[string]any {
	return map[string]any{
		"info": map[string]any{"outcome": "success", "commandType": "devicectl.device.install.app"},
		"result": map[string]any{
			"deviceIdentifier": physicalCoreID,
			"installedApplications": []any{map[string]any{
				"bundleID": "example.app", "databaseSequenceNumber": 3488,
				"installationURL": "file:///private/var/containers/Bundle/Application/installation/Example.app/",
			}},
		},
	}
}

func allowPhysicalInstall(t *testing.T, f *physicalProcessFixture, receipt any) {
	t.Helper()
	f.write(t, "install", receipt)
	raw, err := os.ReadFile(f.p.Tool)
	if err != nil {
		t.Fatal(err)
	}
	branch := `if [ "$1 $2 $3 $4" = 'devicectl device install app' ]; then
 [ "$#" = 9 ] && [ "$5 $6" = '--device ` + physicalUDID + `' ] && [ "$8 $9" = '--json-output /dev/stdout' ] || exit 4
 cat install.json
 exit 0
fi
`
	script := strings.Replace(string(raw), "if [ \"$1 $2 $3 $4\"", branch+"if [ \"$1 $2 $3 $4\"", 1)
	if err := os.WriteFile(f.p.Tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	// The shared fixture already inspected its synthetic preparation. Measure
	// only the install under test, not those setup queries.
	if err := os.WriteFile(filepath.Join(f.root, "physical-commands"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPhysicalInstallRequiresItsOwnDeviceAndBundleCompletion(t *testing.T) {
	for _, scenario := range []string{"success", "embedded app", "wrong device", "wrong bundle", "missing apps", "duplicate bundle", "wrong command", "generic success", "failed outcome", "truncated JSON"} {
		t.Run(scenario, func(t *testing.T) {
			f := physicalProcessTestFixture(t)
			receipt := physicalInstallReceipt()
			info, result := receipt["info"].(map[string]any), receipt["result"].(map[string]any)
			switch scenario {
			case "embedded app":
				result["installedApplications"] = append(result["installedApplications"].([]any), map[string]any{"bundleID": "example.app.clip"})
			case "wrong device":
				result["deviceIdentifier"] = "other-device"
			case "wrong bundle":
				result["installedApplications"] = []any{map[string]any{"bundleID": "other.app"}}
			case "missing apps":
				delete(result, "installedApplications")
			case "duplicate bundle":
				result["installedApplications"] = append(result["installedApplications"].([]any), map[string]any{"bundleID": "example.app"})
			case "wrong command":
				info["commandType"] = "devicectl.device.info.apps"
			case "generic success":
				delete(receipt, "result")
			case "failed outcome":
				info["outcome"] = "failed"
			}
			allowPhysicalInstall(t, f, receipt)
			if scenario == "truncated JSON" {
				if err := os.WriteFile(filepath.Join(f.root, "install.json"), []byte(`{"info":`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			proof, err := f.p.installBundle(ctx, physicalProcessTestDevice(), "example.app", "/fixture/Example.app", providers.Run)
			if scenario == "success" || scenario == "embedded app" {
				if err != nil || proof != "devicectl-install:"+physicalCoreID+":example.app" {
					t.Fatal("matching terminal receipt was not accepted", proof, err)
				}
			} else if err == nil || err.Error() != "IOS_INSTALL_RECEIPT_UNCONFIRMED" || proof != "" {
				t.Fatal("unproven install became successful", proof, err)
			}
			commands, err := os.ReadFile(filepath.Join(f.root, "physical-commands"))
			if err != nil || strings.Count(string(commands), "device install app ") != 1 || strings.Count(string(commands), "device info details ") != 1 || strings.Contains(string(commands), "device info apps ") {
				t.Fatal("install repeated or added a post-install inventory dependency", string(commands), err)
			}
		})
	}
}

func TestPhysicalInstallUsesRemainingAdmittedDeadline(t *testing.T) {
	f := physicalProcessTestFixture(t)
	deadline := time.Now().Add(4 * time.Minute)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	raw, err := json.Marshal(physicalInstallReceipt())
	if err != nil {
		t.Fatal(err)
	}
	called := 0
	started := time.Now()
	proof, err := f.p.installBundle(ctx, physicalProcessTestDevice(), "example.app", "/fixture/Example.app", func(actual context.Context, command providers.Command) ([]byte, error) {
		called++
		inherited, ok := actual.Deadline()
		computedAt := deadline.Add(-command.Timeout)
		if !ok || inherited != deadline || command.Timeout <= 2*time.Minute || computedAt.Before(started) || computedAt.After(time.Now()) {
			t.Fatal("adapter replaced the admitted deadline", inherited, command.Timeout)
		}
		want := []string{"devicectl", "device", "install", "app", "--device", physicalUDID, "/fixture/Example.app", "--json-output", "/dev/stdout"}
		if !reflect.DeepEqual(command.Args, want) {
			t.Fatal(command.Args)
		}
		// A complete native response remains authoritative if the caller's
		// deadline expires before a hypothetical later inventory read.
		cancel()
		return raw, nil
	})
	if err != nil || proof == "" || called != 1 {
		t.Fatal("valid completion erased or installation replayed", proof, err, called)
	}
}

func TestPhysicalInstallPreservesCommandFailureWithoutReplay(t *testing.T) {
	f := physicalProcessTestFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	failure := &providers.CommandError{ExitCode: -1, ContextErr: context.DeadlineExceeded, OutputComplete: true, Stderr: []byte("install progress before disconnect")}
	called := 0
	proof, err := f.p.installBundle(ctx, physicalProcessTestDevice(), "example.app", "/fixture/Example.app", func(context.Context, providers.Command) ([]byte, error) {
		called++
		return nil, failure
	})
	var rejected *providers.AppRejected
	if err != failure || !errors.Is(err, context.DeadlineExceeded) || errors.As(err, &rejected) || proof != "" || called != 1 {
		t.Fatal("lost result was rewritten or retried", proof, err, called)
	}
}

func TestPhysicalInstallRequiresAdmissionBeforeAnyMutation(t *testing.T) {
	for _, scenario := range []string{"missing deadline", "cancelled", "unpaired"} {
		t.Run(scenario, func(t *testing.T) {
			f := physicalProcessTestFixture(t)
			ctx := context.Background()
			if scenario != "missing deadline" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, time.Minute)
				defer cancel()
				if scenario == "cancelled" {
					cancel()
				}
			}
			if scenario == "unpaired" {
				f.docs["details"]["result"].(map[string]any)["properties"].(map[string]any)["connection"].(map[string]any)["pairingState"] = "unpaired"
				f.write(t, "details", f.docs["details"])
			}
			called := false
			proof, err := f.p.installBundle(ctx, physicalProcessTestDevice(), "example.app", "/fixture/Example.app", func(context.Context, providers.Command) ([]byte, error) {
				called = true
				return nil, nil
			})
			var rejected *providers.AppRejected
			if !errors.As(err, &rejected) || called || proof != "" {
				t.Fatal("unadmitted install dispatched", proof, err, called)
			}
		})
	}
}
