package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const simulatorRunnerID = "dev.vilox.mobile.xctrunner"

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
		if label != "UIKitApplication:"+simulatorRunnerID && !strings.HasPrefix(label, "UIKitApplication:"+simulatorRunnerID+"[") {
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

var processLine = regexp.MustCompile(`^\s*([0-9]+)\s+([A-Za-z]{3}\s+[A-Za-z]{3}\s+[ 0-9][0-9]?\s+[0-9]{2}:[0-9]{2}:[0-9]{2}\s+[0-9]{4})\s+(.+?)\s*$`)

func (p *Provider) runnerProof(ctx context.Context, r contracts.PreparationRecord) (map[string]any, error) {
	pid, scheduled, err := p.runnerState(ctx, r.BaseDevice)
	if err != nil || !scheduled || pid == "" {
		return nil, errors.New("IOS_SIMULATOR_RUNNER_PROCESS_UNCONFIRMED")
	}
	raw, err := p.simulator(ctx, r.BaseDevice, "get_app_container", simulatorRunnerID, "app")
	if err != nil {
		return nil, err
	}
	bundle := strings.TrimSpace(string(raw))
	id, _, _ := iosTarget(r.BaseDevice)
	if !filepath.IsAbs(bundle) || strings.ContainsAny(bundle, "\r\n\x00") || !strings.Contains(bundle, "/Devices/"+id+"/data/Containers/Bundle/Application/") {
		return nil, errors.New("IOS_SIMULATOR_RUNNER_CONTAINER_UNCONFIRMED")
	}
	info, err := p.bundleInfo(ctx, bundle)
	if err != nil || info.ID != simulatorRunnerID {
		return nil, errors.New("IOS_SIMULATOR_RUNNER_BUNDLE_MISMATCH")
	}
	executable := filepath.Join(bundle, info.Executable)
	raw, err = providers.Run(ctx, providers.Command{Tool: p.processTool, Args: []string{"-p", pid, "-o", "pid=,lstart=,comm="}})
	match := processLine.FindStringSubmatch(strings.TrimSpace(string(raw)))
	if err != nil || len(match) != 4 || match[1] != pid || match[3] != executable {
		return nil, errors.New("IOS_SIMULATOR_RUNNER_PROCESS_IDENTITY_CHANGED")
	}
	digest, err := providers.ArtifactHash(executable)
	if err != nil || digest != providers.Parameter(r, "runnerExecutableHash") {
		return nil, errors.New("IOS_SIMULATOR_RUNNER_EXECUTABLE_CHANGED")
	}
	return map[string]any{"simulatorRunnerPID": pid, "simulatorRunnerStart": match[2], "simulatorRunnerExecutable": executable, "simulatorRunnerHash": digest}, nil
}

func (p *Provider) ClosePreparationResource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	if resource.Kind == "ios_physical_process" {
		return p.closePhysicalRunner(ctx, r, resource)
	}
	if resource.Kind != "ios_simulator_process" {
		return p.PlatformProvider.ClosePreparationResource(ctx, r, resource)
	}
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return "", errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	launcherClosed := false
	for _, owned := range r.Resources {
		if owned.Kind == "native_launcher" && owned.Status == "closed" {
			launcherClosed = true
		}
	}
	if !launcherClosed {
		return "", errors.New("IOS_SIMULATOR_LAUNCHER_NOT_CLOSED")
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
	proof, err := p.runnerProof(ctx, r)
	if err != nil {
		return "", err
	}
	for _, key := range []string{"simulatorRunnerPID", "simulatorRunnerStart", "simulatorRunnerExecutable", "simulatorRunnerHash"} {
		if providers.BindingString(r, key) == "" || proof[key] != providers.BindingString(r, key) {
			return "", errors.New("IOS_SIMULATOR_RUNNER_OWNER_UNCONFIRMED")
		}
	}
	if _, err := p.simulator(ctx, r.BaseDevice, "terminate", simulatorRunnerID); err != nil {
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

func (p *Provider) Boot(context.Context, contracts.Device) (string, error) {
	return "", errors.New("IOS_BOOT_IDENTITY_GATE_NOT_VERIFIED")
}
