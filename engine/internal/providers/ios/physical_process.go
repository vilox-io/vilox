package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var coreDeviceUUID = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

func (p *Provider) physicalRunnerExecutable(ctx context.Context, descriptor string, entries []providers.ProductEntry, digest string) (string, error) {
	executable := ""
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Path, "/ViloxAutomation-Runner.app/Info.plist") {
			continue
		}
		bundle := filepath.Join(filepath.Dir(descriptor), filepath.Dir(entry.Path))
		info, err := p.bundleInfo(ctx, bundle)
		if err != nil || info.ID != simulatorRunnerID || executable != "" {
			return "", errors.New("IOS_PHYSICAL_RUNNER_PRODUCT_UNCONFIRMED")
		}
		hash, err := providers.ArtifactHash(filepath.Join(bundle, info.Executable))
		if err != nil || hash != digest {
			return "", errors.New("IOS_PHYSICAL_RUNNER_PRODUCT_CHANGED")
		}
		executable = info.Executable
	}
	if executable == "" {
		return "", errors.New("IOS_PHYSICAL_RUNNER_PRODUCT_UNCONFIRMED")
	}
	return executable, nil
}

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
	if properties.Hardware.UDID != udid || properties.Hardware.Platform != "iOS" || properties.Hardware.Reality != "physical" || properties.Connection.State != "connected" || properties.Connection.PairingState != "paired" {
		return "", errors.New("IOS_PHYSICAL_COREDEVICE_IDENTITY_UNCONFIRMED")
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

func (p *Provider) physicalRunnerBundle(ctx context.Context, udid, coreID string) (string, error) {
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
		if app.ID != simulatorRunnerID {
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

type physicalRunnerInventory struct {
	coreID, bundle string
	processes      []physicalProcess
}

func (p *Provider) inspectPhysicalRunner(ctx context.Context, d contracts.Device) (physicalRunnerInventory, error) {
	udid, simulator, err := iosTarget(d)
	if err != nil || simulator || d.DebugTarget != udid {
		return physicalRunnerInventory{}, errors.New("IOS_PHYSICAL_RUNNER_TARGET_REQUIRED")
	}
	coreID, err := p.physicalCoreDevice(ctx, udid)
	if err != nil {
		return physicalRunnerInventory{}, err
	}
	bundle, err := p.physicalRunnerBundle(ctx, udid, coreID)
	if err != nil {
		return physicalRunnerInventory{}, err
	}
	raw, err := p.physicalInfo(ctx, udid, "processes")
	if err != nil {
		return physicalRunnerInventory{}, err
	}
	var response struct {
		Info   struct{ Outcome string } `json:"info"`
		Result struct {
			DeviceIdentifier string            `json:"deviceIdentifier"`
			Processes        []physicalProcess `json:"runningProcesses"`
		} `json:"result"`
	}
	if contracts.DecodeJSON(raw, &response) != nil || response.Info.Outcome != "success" || response.Result.DeviceIdentifier != coreID || len(response.Result.Processes) == 0 {
		return physicalRunnerInventory{}, errors.New("IOS_PHYSICAL_PROCESS_INVENTORY_UNCONFIRMED")
	}
	seen := map[int64]bool{}
	for index, process := range response.Result.Processes {
		if process.PID <= 0 || process.PID > 1<<31-1 || seen[process.PID] {
			return physicalRunnerInventory{}, errors.New("IOS_PHYSICAL_PROCESS_INVENTORY_UNCONFIRMED")
		}
		seen[process.PID] = true
		path, err := physicalFilePath(process.Executable)
		if err != nil {
			return physicalRunnerInventory{}, err
		}
		response.Result.Processes[index].Executable = path
	}
	// A reinstall or device remapping during inventory invalidates the read.
	againBundle, err := p.physicalRunnerBundle(ctx, udid, coreID)
	if err != nil {
		return physicalRunnerInventory{}, err
	}
	againCore, err := p.physicalCoreDevice(ctx, udid)
	if err != nil || againCore != coreID || againBundle != bundle {
		return physicalRunnerInventory{}, errors.New("IOS_PHYSICAL_RUNNER_IDENTITY_CHANGED_DURING_READ")
	}
	return physicalRunnerInventory{coreID: coreID, bundle: bundle, processes: response.Result.Processes}, nil
}

func (p *Provider) physicalRunnerProof(ctx context.Context, r contracts.PreparationRecord) (map[string]any, error) {
	inventory, err := p.inspectPhysicalRunner(ctx, r.BaseDevice)
	if err != nil {
		return nil, err
	}
	name := providers.Parameter(r, "runnerExecutableName")
	if inventory.bundle == "" || name == "" || filepath.Base(name) != name || strings.ContainsAny(name, "\\\x00\r\n") || name == "." || name == ".." {
		return nil, errors.New("IOS_PHYSICAL_RUNNER_OWNER_UNCONFIRMED")
	}
	executable := filepath.Join(inventory.bundle, name)
	pid := ""
	for _, process := range inventory.processes {
		if process.Executable != executable {
			continue
		}
		if pid != "" {
			return nil, errors.New("IOS_PHYSICAL_RUNNER_PROCESS_AMBIGUOUS")
		}
		pid = strconv.FormatInt(process.PID, 10)
	}
	if pid == "" {
		return nil, errors.New("IOS_PHYSICAL_RUNNER_PROCESS_UNCONFIRMED")
	}
	udid, _, _ := iosTarget(r.BaseDevice)
	// The official physical inventory has no process birth or atomic handle.
	// Persist the observed PID for diagnosis, never as authority to terminate it.
	return map[string]any{"physicalRunnerUDID": udid, "physicalRunnerCoreDeviceID": inventory.coreID, "physicalRunnerBundleID": simulatorRunnerID, "physicalRunnerBundlePath": inventory.bundle, "physicalRunnerExecutable": executable, "physicalRunnerPID": pid}, nil
}

func (p *Provider) closePhysicalRunner(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure) (string, error) {
	if resource.ResourceID != r.PreparationID+":ios_physical_process" || resource.OwnerScope != "studio" || resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || r.BaseDevice.DeviceID != r.DeviceID {
		return "", errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	launcherClosed := false
	for _, owned := range r.Resources {
		if owned.ResourceID == r.PreparationID+":native_launcher" && owned.Kind == "native_launcher" && owned.OwnerScope == "studio" && owned.OwnerID == r.PreparationID && owned.DeviceID == r.DeviceID && owned.Status == "closed" && owned.ProofRef != "" {
			launcherClosed = true
		}
	}
	if !launcherClosed {
		return "", errors.New("IOS_PHYSICAL_LAUNCHER_NOT_CLOSED")
	}
	udid, simulator, err := iosTarget(r.BaseDevice)
	bundle := providers.BindingString(r, "physicalRunnerBundlePath")
	name := providers.Parameter(r, "runnerExecutableName")
	pid, pidErr := strconv.ParseInt(providers.BindingString(r, "physicalRunnerPID"), 10, 32)
	if err != nil || simulator || r.BaseDevice.DebugTarget != udid || r.BindingProof["nativeIdentityVerified"] != true ||
		providers.BindingString(r, "physicalRunnerUDID") != udid || !coreDeviceUUID.MatchString(providers.BindingString(r, "physicalRunnerCoreDeviceID")) ||
		providers.BindingString(r, "physicalRunnerBundleID") != simulatorRunnerID || pidErr != nil || pid <= 0 {
		return "", errors.New("IOS_PHYSICAL_RUNNER_OWNER_UNCONFIRMED")
	}
	if !filepath.IsAbs(bundle) || filepath.Clean(bundle) != bundle || !strings.HasSuffix(bundle, ".app") || strings.ContainsAny(bundle, "\\\x00\r\n") ||
		name == "" || filepath.Base(name) != name || name == "." || name == ".." || strings.ContainsAny(name, "\\\x00\r\n") ||
		providers.BindingString(r, "physicalRunnerExecutable") != filepath.Join(bundle, name) {
		return "", errors.New("IOS_PHYSICAL_RUNNER_OWNER_UNCONFIRMED")
	}
	inventory, err := p.inspectPhysicalRunner(ctx, r.BaseDevice)
	if err != nil {
		return "", err
	}
	if inventory.coreID != providers.BindingString(r, "physicalRunnerCoreDeviceID") || inventory.bundle != "" && inventory.bundle != bundle {
		return "", errors.New("IOS_PHYSICAL_RUNNER_OWNER_CHANGED")
	}
	for _, process := range inventory.processes {
		if strings.HasPrefix(process.Executable, bundle+string(filepath.Separator)) {
			return "", errors.New("IOS_PHYSICAL_RUNNER_PROCESS_STILL_PRESENT")
		}
	}
	// Stopping xcodebuild does not close its device process. Only this independent
	// same-device inventory can prove absence; no bare-PID termination is safe.
	return "physical-runner-bundle-process-absent:" + r.PreparationID + ":" + udid + ":" + inventory.coreID, nil
}
