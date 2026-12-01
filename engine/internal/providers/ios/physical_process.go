package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var coreDeviceUUID = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

func (p *Provider) physicalInfo(ctx context.Context, udid, kind string) ([]byte, error) {
	args := []string{"devicectl", "device", "info", kind, "--device", udid, "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}
	if kind == "apps" {
		args = append(args, "--include-all-apps")
	}
	return providers.Run(ctx, providers.Command{Tool: p.Tool, Args: args, Timeout: 5 * time.Second})
}

func (p *Provider) physicalCoreDevice(ctx context.Context, udid string) (string, error) {
	raw, err := p.physicalInfo(ctx, udid, "details")
	if err != nil {
		return "", err
	}
	var response struct {
		Info   struct{ Outcome string } `json:"info"`
		Result struct {
			Identifier string `json:"identifier"`
			Properties struct {
				Hardware   struct{ UDID, Platform, Reality string } `json:"hardware"`
				Connection struct{ State, PairingState string }     `json:"connection"`
			} `json:"properties"`
		} `json:"result"`
	}
	if contracts.DecodeJSON(raw, &response) != nil || response.Info.Outcome != "success" || !coreDeviceUUID.MatchString(response.Result.Identifier) {
		return "", errors.New("IOS_PHYSICAL_COREDEVICE_IDENTITY_UNCONFIRMED")
	}
	properties := response.Result.Properties
	if properties.Hardware.UDID != udid || properties.Hardware.Platform != "iOS" || properties.Hardware.Reality != "physical" {
		return "", errors.New("IOS_PHYSICAL_COREDEVICE_IDENTITY_UNCONFIRMED")
	}
	if properties.Connection.State == "unavailable" {
		return "", errors.New("IOS_PHYSICAL_COREDEVICE_UNAVAILABLE")
	}
	if properties.Connection.State != "connected" || properties.Connection.PairingState != "paired" {
		return "", errors.New("IOS_PHYSICAL_COREDEVICE_NOT_READY")
	}
	return response.Result.Identifier, nil
}

func physicalFilePath(raw string) (string, error) {
	value, err := url.Parse(raw)
	if err != nil || value.Scheme != "file" || value.Host != "" || value.User != nil || value.RawQuery != "" || value.Fragment != "" || !filepath.IsAbs(value.Path) || strings.ContainsAny(value.Path, "\\\x00\r\n") || filepath.Clean(value.Path) != strings.TrimSuffix(value.Path, "/") {
		return "", errors.New("IOS_PHYSICAL_EXECUTABLE_PATH_UNCONFIRMED")
	}
	return filepath.Clean(value.Path), nil
}

func (p *Provider) physicalAppBundle(ctx context.Context, udid, coreID, appID string) (string, error) {
	raw, err := p.physicalInfo(ctx, udid, "apps")
	if err != nil {
		return "", err
	}
	var response struct {
		Info   struct{ Outcome string } `json:"info"`
		Result struct {
			DeviceIdentifier string        `json:"deviceIdentifier"`
			Apps             []physicalApp `json:"apps"`
		} `json:"result"`
	}
	if contracts.DecodeJSON(raw, &response) != nil || response.Info.Outcome != "success" || response.Result.DeviceIdentifier != coreID || response.Result.Apps == nil {
		return "", errors.New("IOS_PHYSICAL_APP_INVENTORY_UNCONFIRMED")
	}
	bundle := ""
	for _, app := range response.Result.Apps {
		if app.ID == "" {
			return "", errors.New("IOS_PHYSICAL_APP_INVENTORY_UNCONFIRMED")
		}
		if app.ID != appID {
			continue
		}
		if bundle != "" {
			return "", errors.New("IOS_PHYSICAL_RUNNER_BUNDLE_AMBIGUOUS")
		}
		bundle, err = physicalFilePath(app.URL)
		if err != nil || !strings.HasSuffix(bundle, ".app") {
			return "", errors.New("IOS_PHYSICAL_RUNNER_BUNDLE_UNCONFIRMED")
		}
	}
	return bundle, nil
}

type physicalAppInventory struct {
	coreID, bundle string
	processes      []physicalProcess
}

func (p *Provider) inspectPhysicalApp(ctx context.Context, d contracts.Device, appID string) (physicalAppInventory, error) {
	udid, simulator, err := iosTarget(d)
	if err != nil || simulator || d.DebugTarget != udid {
		return physicalAppInventory{}, errors.New("IOS_PHYSICAL_RUNNER_TARGET_REQUIRED")
	}
	coreID, err := p.physicalCoreDevice(ctx, udid)
	if err != nil {
		return physicalAppInventory{}, err
	}
	bundle, err := p.physicalAppBundle(ctx, udid, coreID, appID)
	if err != nil {
		return physicalAppInventory{}, err
	}
	raw, err := p.physicalInfo(ctx, udid, "processes")
	if err != nil {
		return physicalAppInventory{}, err
	}
	var response struct {
		Info   struct{ Outcome string } `json:"info"`
		Result struct {
			DeviceIdentifier string            `json:"deviceIdentifier"`
			Processes        []physicalProcess `json:"runningProcesses"`
		} `json:"result"`
	}
	if contracts.DecodeJSON(raw, &response) != nil || response.Info.Outcome != "success" || response.Result.DeviceIdentifier != coreID || len(response.Result.Processes) == 0 {
		return physicalAppInventory{}, errors.New("IOS_PHYSICAL_PROCESS_INVENTORY_UNCONFIRMED")
	}
	seen := map[int64]bool{}
	for index, process := range response.Result.Processes {
		if process.PID <= 0 || process.PID > 1<<31-1 || seen[process.PID] {
			return physicalAppInventory{}, errors.New("IOS_PHYSICAL_PROCESS_INVENTORY_UNCONFIRMED")
		}
		seen[process.PID] = true
		path, err := physicalFilePath(process.Executable)
		if err != nil {
			return physicalAppInventory{}, err
		}
		response.Result.Processes[index].Executable = path
	}
	// A reinstall or device remapping during inventory invalidates the read.
	againBundle, err := p.physicalAppBundle(ctx, udid, coreID, appID)
	if err != nil {
		return physicalAppInventory{}, err
	}
	againCore, err := p.physicalCoreDevice(ctx, udid)
	if err != nil || againCore != coreID || againBundle != bundle {
		return physicalAppInventory{}, errors.New("IOS_PHYSICAL_RUNNER_IDENTITY_CHANGED_DURING_READ")
	}
	return physicalAppInventory{coreID: coreID, bundle: bundle, processes: response.Result.Processes}, nil
}

// Current inventory is scoped by the planned bundle and artifact executable.
// No hello, saved PID, session result or process-birth record grants ownership.
func (p *Provider) physicalRunnerProcess(ctx context.Context, r contracts.PreparationRecord) (physicalAppInventory, *physicalProcess, error) {
	name, err := plannedRunner(r)
	if err != nil {
		return physicalAppInventory{}, nil, err
	}
	inventory, err := p.inspectPhysicalApp(ctx, r.BaseDevice, runnerBundleID)
	if err != nil {
		return inventory, nil, err
	}
	if inventory.bundle != "" && filepath.Base(inventory.bundle) != runnerAppName {
		return inventory, nil, errors.New("IOS_PHYSICAL_RUNNER_INSTALLATION_UNCONFIRMED")
	}
	var main *physicalProcess
	for _, process := range inventory.processes {
		if inventory.bundle == "" {
			if strings.HasSuffix(process.Executable, "/"+runnerAppName+"/"+name) {
				return inventory, nil, errors.New("IOS_PHYSICAL_RUNNER_INSTALLATION_UNCONFIRMED")
			}
			continue
		}
		if !strings.HasPrefix(process.Executable, inventory.bundle+string(filepath.Separator)) {
			if strings.HasSuffix(process.Executable, "/"+runnerAppName+"/"+name) {
				return inventory, nil, errors.New("IOS_PHYSICAL_RUNNER_INSTALLATION_UNCONFIRMED")
			}
			continue
		}
		if process.Executable != filepath.Join(inventory.bundle, name) || main != nil {
			return inventory, nil, errors.New("IOS_PHYSICAL_RUNNER_PROCESS_OWNER_CHANGED")
		}
		current := process
		main = &current
	}
	return inventory, main, nil
}

// A Runner process left installed and running by a previous Engine process is
// replaced, not refused.
func (p *Provider) stopPhysicalRunner(ctx context.Context, r contracts.PreparationRecord) error {
	_, process, err := p.physicalRunnerProcess(ctx, r)
	if err != nil {
		return err
	}
	if process == nil {
		return nil
	}
	udid, simulator, err := iosTarget(r.BaseDevice)
	if err != nil || simulator || r.BaseDevice.DebugTarget != udid {
		return errors.New("IOS_PHYSICAL_RUNNER_TARGET_REQUIRED")
	}
	if err := p.terminatePhysicalProcess(ctx, udid, process.PID, providers.Run); err != nil {
		return fmt.Errorf("IOS_PHYSICAL_RUNNER_STOP_FAILED: %w", err)
	}
	_, again, err := p.physicalRunnerProcess(ctx, r)
	if err != nil {
		return err
	}
	if again != nil {
		return errors.New("IOS_PHYSICAL_RUNNER_STOP_FAILED: runner still present")
	}
	return nil
}

func (p *Provider) closePhysicalRunner(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	if err := ownedRunnerResource(r, resource, "ios_physical_process"); err != nil {
		return "", err
	}
	udid, simulator, err := iosTarget(r.BaseDevice)
	if err != nil || simulator || r.BaseDevice.DebugTarget != udid {
		return "", errors.New("IOS_PHYSICAL_RUNNER_TARGET_REQUIRED")
	}
	inventory, main, err := p.physicalRunnerProcess(ctx, r)
	if err != nil {
		return "", err
	}
	currentPID := int64(0)
	if main != nil {
		currentPID = main.PID
	}
	bundle := inventory.bundle
	if currentPID != 0 {
		// CoreDevice exposes process termination by PID. Use only the main Runner
		// found in the current same-device, installed-bundle inventory above;
		// the preparation's old PID is never a dispatch argument.
		if err := p.terminatePhysicalProcess(ctx, udid, currentPID, providers.Run); err != nil {
			return "", err
		}
		again, err := p.inspectPhysicalApp(ctx, r.BaseDevice, runnerBundleID)
		if err != nil || again.coreID != inventory.coreID || again.bundle != inventory.bundle {
			return "", errors.New("IOS_PHYSICAL_RUNNER_CLOSURE_INVENTORY_UNCONFIRMED")
		}
		for _, process := range again.processes {
			if strings.HasPrefix(process.Executable, bundle+string(filepath.Separator)) {
				return "", errors.New("IOS_PHYSICAL_RUNNER_PROCESS_STILL_PRESENT")
			}
		}
	}
	return "physical-runner-bundle-process-absent:" + r.PreparationID + ":" + udid + ":" + inventory.coreID, nil
}

// The caller supplies a PID from its fresh app-scoped inventory. This check
// only validates the official tool completion; it never finds or caches PIDs.
func (p *Provider) terminatePhysicalProcess(ctx context.Context, udid string, pid int64, run func(context.Context, providers.Command) ([]byte, error)) error {
	raw, err := run(ctx, providers.Command{Tool: p.Tool, Args: []string{
		"devicectl", "device", "process", "terminate", "--device", udid,
		"--pid", strconv.FormatInt(pid, 10), "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json",
	}, Timeout: 10 * time.Second})
	var receipt struct {
		Info struct{ Outcome string } `json:"info"`
	}
	if err != nil || contracts.DecodeJSON(raw, &receipt) != nil || receipt.Info.Outcome != "success" {
		return errors.New("IOS_PROCESS_TERMINATION_UNCONFIRMED")
	}
	return nil
}
