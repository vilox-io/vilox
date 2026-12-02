package ios

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func writeTestIPA(t *testing.T, bundleID string, extra map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.ipa")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(file)
	entries := map[string]string{
		"Payload/Example.app/Info.plist": `{"CFBundleIdentifier":"` + bundleID + `","CFBundleExecutable":"Example","CFBundleSupportedPlatforms":["iPhoneOS"],"DTPlatformName":"iphoneos"}`,
		"Payload/Example.app/Example":    "not a Mach-O",
	}
	for name, value := range extra {
		entries[name] = value
	}
	for name, value := range entries {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write([]byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	if err = archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func testPlists(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plutil")
	if err := os.WriteFile(path, []byte("#!/bin/sh\ncat \"$5\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOrdinaryIPAAdmissionSkipsPlatformBinaryChecks(t *testing.T) {
	artifact := writeTestIPA(t, "com.example.app", nil)
	provider := New("xcrun", nil)
	provider.plistTool = testPlists(t)
	device := contracts.Device{Platform: "ios", Kind: "physical", PlatformIdentityRef: "ios:test-device", Architectures: []string{"arm64"}}
	if err := provider.ValidateInstallArtifact(context.Background(), device, "com.example.app", artifact); err != nil {
		t.Fatalf("ordinary IPA admission reimplemented platform checks: %v", err)
	}
	// The fixture is an iPhoneOS bundle with no declared host architecture. The
	// platform installer/simctl decide whether it can run on a simulator.
	const simulator = "00000000-0000-0000-0000-000000000002"
	simulated := contracts.Device{Platform: "ios", Kind: "simulator", PlatformIdentityRef: providers.IOSSimulatorPrefix + simulator, DebugTarget: simulator, OSVersion: "17.0"}
	if err := provider.ValidateInstallArtifact(context.Background(), simulated, "com.example.app", artifact); err != nil {
		t.Fatalf("ordinary admission kept platform/ABI prechecks: %v", err)
	}
	if err := provider.ValidateInstallArtifact(context.Background(), device, "com.example.other", artifact); err == nil || err.Error() != "IPA_BUNDLE_ID_MISMATCH" {
		t.Fatalf("bundle identity was not enforced: %v", err)
	}
}

func TestUnpackIPAContainsEveryEntry(t *testing.T) {
	artifact := writeTestIPA(t, "com.example.app", map[string]string{"../escaped": "outside"})
	if _, _, err := unpackIPA(artifact); err == nil || err.Error() != "IPA_ENTRY_OUT_OF_SCOPE" {
		t.Fatalf("traversal entry escaped containment: %v", err)
	}
}

func TestPlatformInstallErrorCarriesCoreDeviceMessage(t *testing.T) {
	cause := &providers.CommandError{
		ExitCode:       1,
		OutputComplete: true,
		Stdout:         []byte(`{"info":{"outcome":"failed"},"error":{"domain":"com.apple.dt.CoreDeviceError","code":1,"userInfo":{"NSLocalizedDescription":"The application could not be installed."}}}`),
	}
	err := platformInstallError("", cause)
	if !strings.Contains(err.Error(), "The application could not be installed.") || !strings.HasPrefix(err.Error(), "PLATFORM_COMMAND_FAILED:") {
		t.Fatalf("platform message was not surfaced: %v", err)
	}
	var failure *providers.CommandError
	if !errors.As(err, &failure) {
		t.Fatal("platform message erased the original command failure")
	}
	timeout := &providers.CommandError{ContextErr: context.DeadlineExceeded, OutputComplete: true, Stderr: []byte("still installing")}
	if got := platformInstallError("", timeout); got != timeout || !errors.Is(got, context.DeadlineExceeded) {
		t.Fatal("timeout was rewritten as a confirmed platform failure")
	}
}

func TestSimulatorInstallFailureSurfacesToolMessage(t *testing.T) {
	const udid = "00000000-0000-0000-0000-000000000001"
	tool := filepath.Join(t.TempDir(), "xcrun")
	script := `#!/bin/sh
if [ "$1 $2 $3 $4" = "simctl list devices booted" ]; then
  cat <<'EOF'
{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-17-0":[{"udid":"` + udid + `","name":"iPhone","state":"Booted","isAvailable":true}]}}
EOF
  exit 0
fi
exit 9
`
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	provider := New(tool, nil)
	device := contracts.Device{Platform: "ios", Kind: "simulator", PlatformIdentityRef: providers.IOSSimulatorPrefix + udid, DebugTarget: udid, OSVersion: "17.0"}
	failure := &providers.CommandError{ExitCode: 1, OutputComplete: true, Stderr: []byte("Unable to install\n  because the device is locked")}
	_, err := provider.installBundle(context.Background(), device, "com.example.app", "/fixture/Example.app", func(context.Context, providers.Command) ([]byte, error) {
		return nil, failure
	})
	if !strings.Contains(err.Error(), "IOS_SIMULATOR_INSTALL_UNCONFIRMED: Unable to install because the device is locked") {
		t.Fatalf("simctl failure message was not surfaced: %v", err)
	}
	var command *providers.CommandError
	if !errors.As(err, &command) {
		t.Fatal("simctl failure lost its original command error")
	}
}

func TestSimulatorInstallGrantsPrivacy(t *testing.T) {
	var got providers.Command
	run := func(_ context.Context, command providers.Command) ([]byte, error) {
		got = command
		return nil, nil
	}
	if err := grantSimulatorPrivacy(context.Background(), "xcrun", "00000000-0000-0000-0000-000000000001", "com.example.app", run); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{"simctl", "privacy", "00000000-0000-0000-0000-000000000001", "grant", "all", "com.example.app"}, "\x00")
	if got.Tool != "xcrun" || strings.Join(got.Args, "\x00") != want {
		t.Fatalf("privacy command = %q %#v", got.Tool, got.Args)
	}
}

func TestSimulatorPrivacyFailureIsUnconfirmed(t *testing.T) {
	run := func(context.Context, providers.Command) ([]byte, error) {
		return nil, errors.New("privacy unavailable")
	}
	err := grantSimulatorPrivacy(context.Background(), "xcrun", "00000000-0000-0000-0000-000000000001", "com.example.app", run)
	if err == nil || !strings.Contains(err.Error(), "IOS_SIMULATOR_PRIVACY_GRANT_UNCONFIRMED") {
		t.Fatalf("privacy failure = %v", err)
	}
}
