package ios

import (
	"context"
	"errors"
	"fmt"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"net/url"
	"os"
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
		return "", errors.New("invalid iOS CoreDevice identity")
	}
	properties := response.Result.Properties
	if properties.Hardware.UDID != udid || properties.Hardware.Platform != "iOS" || properties.Hardware.Reality != "physical" {
		return "", errors.New("invalid iOS CoreDevice identity")
	}
	if properties.Connection.State != "connected" || properties.Connection.PairingState != "paired" {
		return "", errors.New("IOS_PHYSICAL_COREDEVICE_NOT_READY")
	}
	return response.Result.Identifier, nil
}

func physicalFilePath(raw string) (string, error) {
	value, err := url.Parse(raw)
	if err != nil || value.Scheme != "file" || value.Host != "" || value.User != nil || value.RawQuery != "" || value.Fragment != "" || !filepath.IsAbs(value.Path) || strings.ContainsAny(value.Path, "\\\x00\r\n") || filepath.Clean(value.Path) != strings.TrimSuffix(value.Path, "/") {
		return "", errors.New("invalid iOS executable path")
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
		return "", errors.New("invalid iOS physical App inventory")
	}
	bundle := ""
	for _, app := range response.Result.Apps {
		if app.ID == "" {
			return "", errors.New("invalid iOS physical App inventory")
		}
		if app.ID != appID {
			continue
		}
		if bundle != "" {
			return "", errors.New("IOS_PHYSICAL_RUNNER_BUNDLE_AMBIGUOUS")
		}
		bundle, err = physicalFilePath(app.URL)
		if err != nil || !strings.HasSuffix(bundle, ".app") {
			return "", errors.New("invalid iOS Runner bundle path")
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
	if contracts.DecodeJSON(raw, &response) != nil || response.Info.Outcome != "success" || response.Result.DeviceIdentifier != coreID {
		return physicalAppInventory{}, errors.New("invalid iOS process inventory")
	}
	seen := map[int64]bool{}
	for index, process := range response.Result.Processes {
		if process.PID <= 0 || process.PID > 1<<31-1 || seen[process.PID] {
			return physicalAppInventory{}, errors.New("invalid iOS process inventory")
		}
		seen[process.PID] = true
		path, err := physicalFilePath(process.Executable)
		if err != nil {
			return physicalAppInventory{}, err
		}
		response.Result.Processes[index].Executable = path
	}
	return physicalAppInventory{coreID: coreID, bundle: bundle, processes: response.Result.Processes}, nil
}

// Current inventory is scoped by the planned bundle and artifact executable.
// No hello, saved PID, session result or process-birth record grants ownership.
func (p *Provider) physicalRunnerProcess(ctx context.Context, r contracts.PreparationRecord) (physicalAppInventory, *physicalProcess, error) {
	name, bundleID, err := plannedRunner(r)
	if err != nil {
		return physicalAppInventory{}, nil, err
	}
	inventory, err := p.inspectPhysicalApp(ctx, r.BaseDevice, bundleID)
	if err != nil {
		return inventory, nil, err
	}
	if inventory.bundle != "" && filepath.Base(inventory.bundle) != runnerAppName {
		return inventory, nil, errors.New("iOS Runner installation does not match the plan")
	}
	var main *physicalProcess
	for _, process := range inventory.processes {
		if inventory.bundle == "" {
			if strings.HasSuffix(process.Executable, "/"+runnerAppName+"/"+name) {
				return inventory, nil, errors.New("iOS Runner installation does not match the plan")
			}
			continue
		}
		if !strings.HasPrefix(process.Executable, inventory.bundle+string(filepath.Separator)) {
			if strings.HasSuffix(process.Executable, "/"+runnerAppName+"/"+name) {
				return inventory, nil, errors.New("iOS Runner installation does not match the plan")
			}
			continue
		}
		if process.Executable != filepath.Join(inventory.bundle, name) || main != nil {
			return inventory, nil, errors.New("iOS Runner process does not match the planned bundle")
		}
		current := process
		main = &current
	}
	return inventory, main, nil
}

// A Runner process left installed and running by a previous Engine process is
// replaced, not refused.
func (p *Provider) stopPhysicalRunner(ctx context.Context, r contracts.PreparationRecord) error {
	udid, simulator, targetErr := iosTarget(r.BaseDevice)
	if targetErr != nil || simulator || r.BaseDevice.DebugTarget != udid {
		return errors.New("IOS_PHYSICAL_RUNNER_TARGET_REQUIRED")
	}
	// The device process and its Mac-side xcodebuild host are one runner.
	// Terminating only the device half leaves a live host holding the
	// testmanagerd channel: the next xcodebuild then loses the launcher's
	// handshake and exits before the first hello, which is exactly the
	// first-prepare-fails/second-succeeds shape a leftover host produces.
	// Simulator preparation already reaps these hosts; physical owns the same.
	raw, err := providers.Run(ctx, providers.Command{Tool: p.processTool, Args: []string{"-axo", "pid=,command="}, Timeout: 3 * time.Second})
	if err != nil {
		return fmt.Errorf("IOS_PHYSICAL_RUNNER_STOP_FAILED: %w", err)
	}
	if err := stopLeftoverRunnerHosts(ctx, leftoverRunnerHosts(raw, udid, os.Getpid())); err != nil {
		return err
	}
	_, process, err := p.physicalRunnerProcess(ctx, r)
	if err != nil {
		return err
	}
	if process == nil {
		return nil
	}
	if err := p.terminatePhysicalProcess(ctx, udid, process.PID, providers.Run); err != nil {
		return fmt.Errorf("IOS_PHYSICAL_RUNNER_STOP_FAILED: %w", err)
	}
	// devicectl terminate only posts the signal; the receipt does not prove
	// the process is gone. The replacement runner binds one fixed tunnel
	// port, so launching before the exit completes loses the bind and the
	// launcher exits before hello. Confirm the exit against the live process
	// inventory within this preparation's own deadline.
	return p.confirmPhysicalProcessExit(ctx, r, process.PID)
}

// confirmPhysicalProcessExit reads the device process inventory until the
// exact terminated PID is absent or the caller's deadline ends preparation
// anyway. devicectl reports the termination of a large or busy process
// before the kernel finishes tearing it down; the readback is the only
// authoritative evidence the fixed runner port is free again.
func (p *Provider) confirmPhysicalProcessExit(ctx context.Context, r contracts.PreparationRecord, pid int64) error {
	for {
		_, bundleID, planErr := plannedRunner(r)
		if planErr != nil {
			return planErr
		}
		inventory, err := p.inspectPhysicalApp(ctx, r.BaseDevice, bundleID)
		if err != nil {
			return err
		}
		alive := false
		for _, process := range inventory.processes {
			if process.PID == pid {
				alive = true
				break
			}
		}
		if !alive {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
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
	if err != nil {
		return err
	}
	if contracts.DecodeJSON(raw, &receipt) != nil || receipt.Info.Outcome != "success" {
		return errors.New("devicectl process terminate returned no success receipt")
	}
	return nil
}
