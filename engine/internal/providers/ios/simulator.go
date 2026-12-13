package ios

import (
	"context"
	"errors"
	"fmt"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

func iosTarget(d contracts.Device) (string, bool, error) {
	if d.Platform != "ios" {
		return "", false, errors.New("IOS_TARGET_REQUIRED")
	}
	if d.Kind == "simulator" {
		id, ok := providers.IOSSimulatorUDID(d.PlatformIdentityRef)
		if !ok || id != d.DebugTarget {
			return "", false, errors.New("IOS_SIMULATOR_TARGET_IDENTITY_REQUIRED")
		}
		return id, true, nil
	}
	if d.Kind != "physical" || !strings.HasPrefix(d.PlatformIdentityRef, "ios:") || strings.HasPrefix(d.PlatformIdentityRef, providers.IOSSimulatorPrefix) {
		return "", false, errors.New("IOS_TARGET_KIND_REQUIRED")
	}
	id := strings.TrimPrefix(d.PlatformIdentityRef, "ios:")
	if id == "" || strings.ContainsAny(id, " :\t\r\n,") {
		return "", false, errors.New("IOS_DEBUG_IDENTITY_INVALID")
	}
	return id, false, nil
}

func (p *Provider) simulator(ctx context.Context, d contracts.Device, args ...string) ([]byte, error) {
	if len(args) == 0 {
		return nil, errors.New("IOS_SIMULATOR_OPERATION_REQUIRED")
	}
	id, isSimulator, err := iosTarget(d)
	if err != nil || !isSimulator {
		return nil, errors.New("IOS_SIMULATOR_TARGET_REQUIRED")
	}
	if err := providers.VerifyIOSSimulator(ctx, p.Tool, d); err != nil {
		return nil, err
	}
	return providers.Run(ctx, providers.Command{Tool: p.Tool, Args: append([]string{"simctl", args[0], id}, args[1:]...)})
}

func parseRunnerInventory(raw []byte) (string, bool, error) {
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) < 1 || strings.Join(strings.Fields(lines[0]), " ") != "PID Status Label" {
		return "", false, errors.New("IOS_SIMULATOR_PROCESS_INVENTORY_INVALID")
	}
	pid := ""
	scheduled := false
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return "", false, errors.New("IOS_SIMULATOR_PROCESS_INVENTORY_INVALID")
		}
		if _, err := strconv.ParseInt(fields[1], 10, 64); err != nil {
			return "", false, errors.New("IOS_SIMULATOR_PROCESS_INVENTORY_INVALID")
		}
		if fields[0] != "-" {
			n, err := strconv.ParseUint(fields[0], 10, 32)
			if err != nil || n == 0 {
				return "", false, errors.New("IOS_SIMULATOR_PROCESS_INVENTORY_INVALID")
			}
		}
		label := fields[2]
		if label != "UIKitApplication:"+builtRunnerBundleID && !strings.HasPrefix(label, "UIKitApplication:"+builtRunnerBundleID+"[") {
			continue
		}
		if scheduled {
			return "", false, errors.New("IOS_SIMULATOR_RUNNER_AMBIGUOUS")
		}
		scheduled = true
		if fields[0] != "-" {
			pid = fields[0]
		}
	}
	return pid, scheduled, nil
}

func (p *Provider) runnerState(ctx context.Context, d contracts.Device) (string, bool, error) {
	raw, err := p.simulator(ctx, d, "spawn", "launchctl", "list")
	if err != nil {
		return "", false, err
	}
	return parseRunnerInventory(raw)
}

// ps flattens argv, including spaces in the Xcode path and destination.
// The destination alone also matches unrelated tests on this simulator.
func viloxRunnerHosts(psOutput []byte, destination string) []int {
	var hosts []int
	for _, line := range strings.Split(string(psOutput), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			continue
		}
		executable, args, found := strings.Cut(strings.Join(fields[1:], " "), " test-without-building ")
		if !found || filepath.Base(executable) != "xcodebuild" {
			continue
		}
		if strings.Contains(" "+args+" ", " -destination "+destination+" ") && slices.Contains(fields, runnerOnlyTesting) {
			hosts = append(hosts, pid)
		}
	}
	return hosts
}

func (p *Provider) stopViloxRunnerHosts(ctx context.Context, destination string) error {
	raw, err := providers.HostProcessArgs(ctx, p.processTool, "xcodebuild", "pid=,command=")
	if err != nil {
		return fmt.Errorf("IOS_RUNNER_HOST_SCAN_FAILED: %w", err)
	}
	for _, pid := range viloxRunnerHosts(raw, destination) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("IOS_RUNNER_HOST_TERMINATE_FAILED: %w", err)
		}
	}
	return nil
}

// A new prepare replaces whatever a previous Engine left: stop leftover xcodebuild Runner hosts for this simulator, then terminate a scheduled Runner.
func (p *Provider) stopScheduledSimulatorRunner(ctx context.Context, d contracts.Device) error {
	udid, _, err := iosTarget(d)
	if err != nil {
		return err
	}
	if err := p.stopViloxRunnerHosts(ctx, "platform=iOS Simulator,id="+udid); err != nil {
		return err
	}
	pid, scheduled, err := p.runnerState(ctx, d)
	if err != nil {
		return err
	}
	if !scheduled || pid == "" {
		return nil
	}
	if _, err := p.simulator(ctx, d, "terminate", builtRunnerBundleID); err != nil {
		return fmt.Errorf("IOS_SIMULATOR_RUNNER_STOP_FAILED: %w", err)
	}
	return nil
}
