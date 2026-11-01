package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"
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
		if label != "UIKitApplication:"+runnerBundleID && !strings.HasPrefix(label, "UIKitApplication:"+runnerBundleID+"[") {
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

func (p *Provider) currentSimulatorRunner(ctx context.Context, r contracts.PreparationRecord) (string, error) {
	pid, scheduled, err := p.runnerState(ctx, r.BaseDevice)
	if err != nil || !scheduled || pid == "" {
		return "", errors.New("IOS_SIMULATOR_RUNNER_PROCESS_UNCONFIRMED")
	}
	raw, err := p.simulator(ctx, r.BaseDevice, "get_app_container", runnerBundleID, "app")
	if err != nil {
		return "", err
	}
	bundle := strings.TrimSpace(string(raw))
	id, _, _ := iosTarget(r.BaseDevice)
	if !filepath.IsAbs(bundle) || strings.ContainsAny(bundle, "\r\n\x00") || !strings.Contains(bundle, "/Devices/"+id+"/data/Containers/Bundle/Application/") {
		return "", errors.New("IOS_SIMULATOR_RUNNER_CONTAINER_UNCONFIRMED")
	}
	info, err := p.bundleInfo(ctx, bundle)
	if err != nil || info.ID != runnerBundleID || info.Executable != providers.Parameter(r, "runnerExecutableName") {
		return "", errors.New("IOS_SIMULATOR_RUNNER_BUNDLE_MISMATCH")
	}
	executable := filepath.Join(bundle, info.Executable)
	raw, err = providers.Run(ctx, providers.Command{Tool: p.processTool, Args: []string{"-p", pid, "-o", "pid=,comm="}})
	line := strings.TrimSpace(string(raw))
	fields := strings.Fields(line)
	if err != nil || len(fields) < 2 || fields[0] != pid || strings.ContainsAny(line, "\r\n") || strings.TrimSpace(strings.TrimPrefix(line, fields[0])) != executable {
		return "", errors.New("IOS_SIMULATOR_RUNNER_PROCESS_IDENTITY_CHANGED")
	}
	return pid, nil
}

func (p *Provider) ClosePreparationResource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	if resource.Kind == "private_material" {
		if err := requireRunnerDiagnosticCheckpoint(r, resource); err != nil {
			return "", err
		}
	}
	if resource.Kind == "ios_physical_process" {
		return p.closePhysicalRunner(ctx, r, resource)
	}
	if resource.Kind != "ios_simulator_process" {
		return p.PlatformProvider.ClosePreparationResource(ctx, r, resource)
	}
	if err := ownedRunnerResource(r, resource, "ios_simulator_process"); err != nil {
		return "", err
	}
	pid, scheduled, err := p.runnerState(ctx, r.BaseDevice)
	if err != nil {
		return "", err
	}
	if !scheduled {
		return "simulator-runner-job-absent:" + r.PreparationID, nil
	}
	if pid == "" {
		return "", errors.New("IOS_SIMULATOR_RUNNER_JOB_STILL_SCHEDULED")
	}
	currentPID, err := p.currentSimulatorRunner(ctx, r)
	if err != nil {
		return "", err
	}
	if currentPID != pid {
		return "", errors.New("IOS_SIMULATOR_RUNNER_CHANGED_DURING_READ")
	}
	if _, err := p.simulator(ctx, r.BaseDevice, "terminate", runnerBundleID); err != nil {
		return "", errors.New("IOS_SIMULATOR_RUNNER_TERMINATION_UNCONFIRMED")
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		_, scheduled, err := p.runnerState(ctx, r.BaseDevice)
		if err != nil {
			return "", err
		}
		if !scheduled {
			return "owned-ios-simulator-runner-closed:" + r.PreparationID + ":" + pid, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			return "", errors.New("IOS_SIMULATOR_RUNNER_STILL_PRESENT")
		case <-time.After(100 * time.Millisecond):
		}
	}
}
