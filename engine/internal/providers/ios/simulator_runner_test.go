package ios

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

const runnerTestSimulatorID = "00000000-0000-0000-0000-000000000003"

func fakeSimulatorTool(t *testing.T, state string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "xcrun")
	body := fmt.Sprintf(`#!/bin/sh
state=%q
fail=%q
disappear=%q
terminated=%q
case "$1 $2" in
"simctl list")
	cat <<'JSON'
{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-17-0":[{"udid":"%s","name":"iPhone","state":"Booted","isAvailable":true}]}}
JSON
	;;
"simctl spawn")
	if [ -f "$state" ]; then
		printf 'PID Status Label\n%%s 0 UIKitApplication:%s\n' "$(cat "$state")"
		if [ -f "$disappear" ]; then
			rm -f "$state" "$disappear"
		fi
	else
		printf 'PID Status Label\n'
	fi
	;;
"simctl terminate")
	touch "$terminated"
	if [ -f "$fail" ]; then
		echo "terminate failed" >&2
		exit 3
	fi
	rm -f "$state"
	;;
*)
	exit 2
	;;
esac
`, state, state+".fail", state+".disappear", state+".terminated", runnerTestSimulatorID, runnerBundleID)
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	return script
}

func runnerTestDevice() contracts.Device {
	return contracts.Device{Platform: "ios", Kind: "simulator", PlatformIdentityRef: providers.IOSSimulatorPrefix + runnerTestSimulatorID, DebugTarget: runnerTestSimulatorID}
}

func TestLeftoverRunnerHosts(t *testing.T) {
	psOutput := []byte(`100 xcodebuild test-without-building -xctestrun /tmp/run.xctestrun -destination platform=iOS Simulator,id=` + runnerTestSimulatorID + `
101 xcodebuild test-without-building -destination platform=iOS Simulator,id=11111111-1111-1111-1111-111111111111
102 xcodebuild build-for-testing -destination platform=iOS Simulator,id=` + runnerTestSimulatorID + `
103 /usr/bin/other test-without-building id=` + runnerTestSimulatorID + `
not-a-pid xcodebuild test-without-building id=` + runnerTestSimulatorID)
	tests := []struct {
		name string
		self int
		want []int
	}{
		{name: "target hosts", self: 99, want: []int{100}},
		{name: "skip engine", self: 100},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := leftoverRunnerHosts(psOutput, runnerTestSimulatorID, test.self); !slices.Equal(got, test.want) {
				t.Fatalf("leftoverRunnerHosts() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestStopScheduledSimulatorRunnerTerminatesLeftover(t *testing.T) {
	state := filepath.Join(t.TempDir(), "scheduled")
	if err := os.WriteFile(state, []byte("321"), 0600); err != nil {
		t.Fatal(err)
	}
	provider := New(fakeSimulatorTool(t, state), nil)
	if err := provider.stopScheduledSimulatorRunner(context.Background(), runnerTestDevice()); err != nil {
		t.Fatalf("scheduled leftover runner was not replaced: %v", err)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("leftover runner was not terminated")
	}
}

func TestStopScheduledSimulatorRunnerPollsWhenJobIsNotRunning(t *testing.T) {
	state := filepath.Join(t.TempDir(), "scheduled")
	if err := os.WriteFile(state, []byte("-"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state+".disappear", nil, 0600); err != nil {
		t.Fatal(err)
	}
	provider := New(fakeSimulatorTool(t, state), nil)
	if err := provider.stopScheduledSimulatorRunner(context.Background(), runnerTestDevice()); err != nil {
		t.Fatalf("scheduled but stopped Runner was not accepted: %v", err)
	}
	if _, err := os.Stat(state + ".terminated"); !os.IsNotExist(err) {
		t.Fatal("simctl terminate was called for a Runner with no pid")
	}
}

func TestStopScheduledSimulatorRunnerLeavesAbsentRunnerAlone(t *testing.T) {
	state := filepath.Join(t.TempDir(), "scheduled")
	provider := New(fakeSimulatorTool(t, state), nil)
	if err := provider.stopScheduledSimulatorRunner(context.Background(), runnerTestDevice()); err != nil {
		t.Fatalf("absent runner was not accepted: %v", err)
	}
}

func TestStopScheduledSimulatorRunnerPollsAfterTerminationFailure(t *testing.T) {
	state := filepath.Join(t.TempDir(), "scheduled")
	if err := os.WriteFile(state, []byte("321"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{".fail", ".disappear"} {
		if err := os.WriteFile(state+marker, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	provider := New(fakeSimulatorTool(t, state), nil)
	if err := provider.stopScheduledSimulatorRunner(context.Background(), runnerTestDevice()); err != nil {
		t.Fatalf("Runner that left launchctl after termination failure was not accepted: %v", err)
	}
}

func TestStopScheduledSimulatorRunnerReportsTerminationFailure(t *testing.T) {
	state := filepath.Join(t.TempDir(), "scheduled")
	if err := os.WriteFile(state, []byte("321"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state+".fail", nil, 0600); err != nil {
		t.Fatal(err)
	}
	provider := New(fakeSimulatorTool(t, state), nil)
	err := provider.stopScheduledSimulatorRunner(context.Background(), runnerTestDevice())
	if err == nil || !strings.HasPrefix(err.Error(), "IOS_SIMULATOR_RUNNER_STOP_FAILED: ") {
		t.Fatalf("termination failure was not reported: %v", err)
	}
	var command *providers.CommandError
	if !errors.As(err, &command) {
		t.Fatalf("platform error was not retained: %v", err)
	}
}
