package ios

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
)

func (p *Provider) Apps(ctx context.Context, d contracts.Device) (contracts.AppInventory, error) {
	id, simulator, err := iosTarget(d)
	if err != nil {
		return contracts.AppInventory{}, err
	}
	apps := []contracts.InstalledApp{}
	source := "simctl-listapps"
	if simulator {
		raw, err := p.simulator(ctx, d, "listapps")
		if err != nil {
			return contracts.AppInventory{}, err
		}
		raw, err = providers.Run(ctx, providers.Command{Tool: p.plistTool, Args: []string{"-convert", "json", "-o", "-", "-"}, Stdin: raw})
		if err != nil {
			return contracts.AppInventory{}, err
		}
		var entries map[string]struct {
			ID      string `json:"CFBundleIdentifier"`
			Name    string `json:"CFBundleDisplayName"`
			Version string `json:"CFBundleShortVersionString"`
		}
		if contracts.DecodeJSON(raw, &entries) != nil || entries == nil {
			return contracts.AppInventory{}, errors.New("IOS_SIMULATOR_APP_INVENTORY_UNCONFIRMED")
		}
		for key, entry := range entries {
			if !providers.ValidAppID(key) || entry.ID != key {
				return contracts.AppInventory{}, errors.New("IOS_SIMULATOR_APP_INVENTORY_UNCONFIRMED")
			}
			apps = append(apps, contracts.InstalledApp{AppID: key, Name: entry.Name, Version: entry.Version})
		}
		if err := providers.VerifyIOSSimulator(ctx, p.Tool, d); err != nil {
			return contracts.AppInventory{}, err
		}
	} else {
		source = "devicectl-app-inventory"
		core, err := p.physicalCoreDevice(ctx, id)
		if err != nil {
			return contracts.AppInventory{}, err
		}
		raw, err := p.physicalInfo(ctx, id, "apps")
		if err != nil {
			return contracts.AppInventory{}, err
		}
		var response struct {
			Info   struct{ Outcome string } `json:"info"`
			Result struct {
				Device string `json:"deviceIdentifier"`
				Apps   []struct {
					ID      string `json:"bundleIdentifier"`
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"apps"`
			} `json:"result"`
		}
		if contracts.DecodeJSON(raw, &response) != nil || response.Info.Outcome != "success" || response.Result.Device != core || response.Result.Apps == nil {
			return contracts.AppInventory{}, errors.New("IOS_PHYSICAL_APP_INVENTORY_UNCONFIRMED")
		}
		seen := map[string]bool{}
		for _, entry := range response.Result.Apps {
			if !providers.ValidAppID(entry.ID) || seen[entry.ID] {
				return contracts.AppInventory{}, errors.New("IOS_PHYSICAL_APP_INVENTORY_UNCONFIRMED")
			}
			seen[entry.ID] = true
			apps = append(apps, contracts.InstalledApp{AppID: entry.ID, Name: entry.Name, Version: entry.Version})
		}
		if again, err := p.physicalCoreDevice(ctx, id); err != nil || again != core {
			return contracts.AppInventory{}, errors.New("IOS_PHYSICAL_APP_INVENTORY_IDENTITY_CHANGED")
		}
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].AppID < apps[j].AppID })
	return contracts.AppInventory{DeviceID: d.DeviceID, Apps: apps, Scope: "platform-visible-installed-apps", Complete: true, Source: source, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano)}, nil
}

func (p *Provider) AppArtifactIdentity(ctx context.Context, d contracts.Device, file string) (string, error) {
	bundle, cleanup, err := unpackIPA(file)
	if err != nil {
		return "", err
	}
	defer cleanup()
	info, err := p.bundleInfo(ctx, bundle)
	if err != nil {
		return "", err
	}
	return info.ID, nil
}

func (p *Provider) ExecuteApp(ctx context.Context, d contracts.Device, r providers.AppRequest, commands providers.AppCommands) (string, error) {
	if r.Action == "ios-agent-control" {
		return p.executeAgentControlTool(ctx, d, r, commands)
	}
	if err := providers.ValidateAppRequest(r); err != nil {
		return "", providers.RejectApp(err)
	}
	id, simulator, err := iosTarget(d)
	if err != nil {
		return "", providers.RejectApp(err)
	}
	if r.Action == "open-url" {
		return "", providers.RejectApp(errors.New("IOS_APP_SCOPED_URL_UNSUPPORTED"))
	}
	if r.Action == "install" {
		bundle, cleanup, err := unpackIPA(r.Artifact)
		if err != nil {
			return "", providers.RejectApp(err)
		}
		defer cleanup()
		if err := p.validateInstallBundle(ctx, d, bundle, r.AppID); err != nil {
			return "", providers.RejectApp(err)
		}
		return p.installBundle(ctx, d, r.AppID, bundle, commands.Run)
	}
	core := ""
	if simulator {
		if err := providers.VerifyIOSSimulator(ctx, p.Tool, d); err != nil {
			return "", providers.RejectApp(err)
		}
	} else {
		core, err = p.physicalCoreDevice(ctx, id)
		if err != nil {
			return "", providers.RejectApp(err)
		}
	}
	if r.Action == "terminate" && !simulator {
		return p.terminatePhysicalApp(ctx, d, r.AppID, commands)
	}
	if simulator {
		raw, err := commands.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"simctl", r.Action, id, r.AppID}})
		if err != nil {
			return "", err
		}
		if r.Action == "launch" && !regexp.MustCompile(`(?m)^`+regexp.QuoteMeta(r.AppID)+`: [0-9]+\r?$`).Match(raw) {
			return "", errors.New("IOS_SIMULATOR_LAUNCH_RECEIPT_UNCONFIRMED")
		}
		if err := providers.VerifyIOSSimulator(ctx, p.Tool, d); err != nil {
			return "", err
		}
		return "simctl-" + r.Action + ":" + r.AppID + ":" + digest.Hash(raw), nil
	}
	args := []string{"devicectl", "device", "process", "launch", "--device", id, r.AppID}
	if r.Action == "uninstall" {
		args = []string{"devicectl", "device", "uninstall", "app", "--device", id, r.AppID}
	}
	args = append(args, "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json")
	raw, err := commands.Run(ctx, providers.Command{Tool: p.Tool, Args: args, Timeout: time.Minute})
	var receipt struct {
		Info struct{ Outcome string } `json:"info"`
	}
	if err != nil || contracts.DecodeJSON(raw, &receipt) != nil || receipt.Info.Outcome != "success" {
		return "", errors.New("IOS_APP_TOOL_RECEIPT_UNCONFIRMED")
	}
	if r.Action == "uninstall" {
		installed, err := p.installed(ctx, d, r.AppID)
		if err != nil || installed {
			return "", errors.New("IOS_UNINSTALL_INVENTORY_UNCONFIRMED")
		}
	}
	if again, err := p.physicalCoreDevice(ctx, id); err != nil || again != core {
		return "", errors.New("IOS_PHYSICAL_APP_OPERATION_IDENTITY_CHANGED")
	}
	return "devicectl-" + r.Action + ":" + r.AppID + ":" + digest.Hash(raw), nil
}

var _ providers.AppManager = (*Provider)(nil)

func (p *Provider) terminatePhysicalApp(ctx context.Context, d contracts.Device, appID string, commands providers.AppCommands) (string, error) {
	identity, simulator, err := iosTarget(d)
	if err != nil || simulator {
		return "", providers.RejectApp(errors.New("IOS_PHYSICAL_TARGET_REQUIRED"))
	}
	before, err := p.inspectPhysicalApp(ctx, d, appID)
	if err != nil {
		return "", providers.RejectApp(err)
	}
	if before.bundle == "" {
		return "physical-app-not-installed:" + appID, nil
	}
	pid := int64(0)
	childPresent := false
	for _, process := range before.processes {
		if !strings.HasPrefix(process.Executable, before.bundle+string(filepath.Separator)) {
			continue
		}
		childPresent = true
		if filepath.Dir(process.Executable) != before.bundle {
			continue
		}
		if pid != 0 {
			return "", providers.RejectApp(errors.New("IOS_PHYSICAL_APP_MAIN_PROCESS_AMBIGUOUS"))
		}
		pid = process.PID
	}
	if pid == 0 {
		if childPresent {
			return "", providers.RejectApp(errors.New("IOS_PHYSICAL_APP_MAIN_PROCESS_UNCONFIRMED"))
		}
		return "physical-app-process-absent:" + appID, nil
	}
	if err := p.terminatePhysicalProcess(ctx, identity, pid, commands.Run); err != nil {
		return "", err
	}
	after, err := p.inspectPhysicalApp(ctx, d, appID)
	if err != nil || after.coreID != before.coreID || after.bundle != before.bundle {
		return "", errors.New("IOS_PHYSICAL_APP_CLOSURE_IDENTITY_CHANGED")
	}
	for _, process := range after.processes {
		if strings.HasPrefix(process.Executable, before.bundle+string(filepath.Separator)) {
			return "", errors.New("IOS_PHYSICAL_APP_PROCESS_STILL_PRESENT")
		}
	}
	return "physical-app-process-closed:" + appID + ":" + before.coreID, nil
}

// PreparedAppLifecycle selects XCTest activation for management launch without
// restarting an already running App. Unprepared management keeps CoreDevice.
func (p *Provider) PreparedAppLifecycle(d contracts.Device, action string) (string, error) {
	agent, err := p.Registry.Get(d)
	if err != nil {
		return "", err
	}
	if agent.ConnectionGeneration() != d.ConnectionGeneration {
		return "", providers.ErrNativeControlIdentityChanged
	}
	switch action {
	case "launch":
		return "activate", nil
	case "terminate":
		return "terminate", nil
	default:
		return "", errors.New("APP_NATIVE_LIFECYCLE_UNSUPPORTED")
	}
}

var _ providers.PreparedAppLifecycle = (*Provider)(nil)
