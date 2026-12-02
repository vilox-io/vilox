package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (p *Provider) installed(ctx context.Context, d contracts.Device, app string) (bool, error) {
	identity, simulator, err := iosTarget(d)
	if err != nil {
		return false, err
	}
	if simulator {
		raw, err := p.simulator(ctx, d, "listapps")
		if err != nil {
			return false, err
		}
		converted, err := providers.Run(ctx, providers.Command{Tool: p.plistTool, Args: []string{"-convert", "json", "-o", "-", "-"}, Stdin: raw})
		if err != nil {
			return false, err
		}
		var apps map[string]any
		if contracts.DecodeJSON(converted, &apps) != nil || apps == nil {
			return false, errors.New("IOS_SIMULATOR_APP_INVENTORY_UNCONFIRMED")
		}
		_, found := apps[app]
		return found, nil
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devicectl", "device", "info", "apps", "--device", identity, "--json-output", "/dev/stdout", "--omit-deprecated-fields-in-json"}})
	if err != nil {
		return false, err
	}
	var response struct {
		Info struct {
			Outcome string `json:"outcome"`
		} `json:"info"`
		Result struct {
			Apps []struct {
				ID string `json:"bundleIdentifier"`
			} `json:"apps"`
		} `json:"result"`
	}
	if contracts.DecodeJSON(raw, &response) != nil || response.Info.Outcome != "success" || response.Result.Apps == nil {
		return false, errors.New("IOS_PHYSICAL_APP_INVENTORY_UNCONFIRMED")
	}
	for _, value := range response.Result.Apps {
		if value.ID == app {
			return true, nil
		}
	}
	return false, nil
}

func (p *Provider) installBundle(ctx context.Context, d contracts.Device, app, bundle string, run func(context.Context, providers.Command) ([]byte, error)) (string, error) {
	identity, simulator, err := iosTarget(d)
	if err != nil {
		return "", err
	}
	if simulator {
		if err := providers.VerifyIOSSimulator(ctx, p.Tool, d); err != nil {
			return "", err
		}
		if _, err := run(ctx, providers.Command{Tool: p.Tool, Args: []string{"simctl", "install", identity, bundle}}); err != nil {
			return "", platformInstallError("IOS_SIMULATOR_INSTALL_UNCONFIRMED", err)
		}
		if err := grantSimulatorPrivacy(ctx, p.Tool, identity, app, run); err != nil {
			return "", err
		}
		raw, err := p.simulator(ctx, d, "get_app_container", app, "app")
		if err != nil {
			return "", err
		}
		installed := strings.TrimSpace(string(raw))
		if !filepath.IsAbs(installed) || !strings.Contains(installed, "/Devices/"+identity+"/data/Containers/Bundle/Application/") || strings.ContainsAny(installed, "\r\n\x00") {
			return "", errors.New("IOS_SIMULATOR_INSTALLED_CONTAINER_UNCONFIRMED")
		}
		if err := p.validateInstallBundle(ctx, d, installed, app); err != nil {
			return "", err
		}
		expected, err := p.bundleInfo(ctx, bundle)
		if err != nil {
			return "", err
		}
		actual, err := p.bundleInfo(ctx, installed)
		if err != nil {
			return "", err
		}
		expectedHash, err := providers.ArtifactHash(filepath.Join(bundle, expected.Executable))
		if err != nil {
			return "", err
		}
		actualHash, err := providers.ArtifactHash(filepath.Join(installed, actual.Executable))
		if err != nil || actualHash != expectedHash {
			return "", errors.New("IOS_SIMULATOR_INSTALLED_BYTES_MISMATCH")
		}
		return "simctl-install-and-executable-readback:" + app + ":" + actualHash, nil
	}
	// The admitted operation owns the deadline, including package preparation.
	// Do not kill devicectl earlier with a second, adapter-local install timer.
	deadline, ok := ctx.Deadline()
	if !ok {
		return "", providers.RejectApp(errors.New("IOS_INSTALL_DEADLINE_REQUIRED"))
	}
	core, err := p.physicalCoreDevice(ctx, identity)
	if err != nil {
		return "", providers.RejectApp(err)
	}
	if err := ctx.Err(); err != nil {
		return "", providers.RejectApp(err)
	}
	args := physicalInstallArgs(identity, bundle)
	raw, err := run(ctx, providers.Command{Tool: p.Tool, Args: args, Timeout: time.Until(deadline)})
	if err != nil {
		var failure *providers.CommandError
		if errors.As(err, &failure) && failure.ExitCode == 1 && failure.OutputComplete && failure.ContextErr == nil && failure.Signal == nil {
			if terminal := physicalInstallStorageFailure(args, bundle, failure.Stdout, failure.Stderr); terminal != nil {
				return "", terminal
			}
		}
		return "", platformInstallError("", err)
	}
	var receipt struct {
		Info struct {
			Outcome     string `json:"outcome"`
			CommandType string `json:"commandType"`
		} `json:"info"`
		Result struct {
			Device string `json:"deviceIdentifier"`
			Apps   []struct {
				ID string `json:"bundleID"`
			} `json:"installedApplications"`
		} `json:"result"`
	}
	if contracts.DecodeJSON(raw, &receipt) != nil || receipt.Info.Outcome != "success" || receipt.Info.CommandType != "devicectl.device.install.app" || receipt.Result.Device != core {
		return "", errors.New("IOS_INSTALL_RECEIPT_UNCONFIRMED")
	}
	found := false
	seen := map[string]bool{}
	for _, installed := range receipt.Result.Apps {
		if !providers.ValidAppID(installed.ID) || seen[installed.ID] {
			return "", errors.New("IOS_INSTALL_RECEIPT_UNCONFIRMED")
		}
		seen[installed.ID] = true
		found = found || installed.ID == app
	}
	if !found {
		return "", errors.New("IOS_INSTALL_RECEIPT_UNCONFIRMED")
	}
	// This command's native completion names the device and installed bundle.
	// A later inventory read cannot strengthen it and must not erase success
	// if that unrelated query disconnects or reaches the operation deadline.
	return "devicectl-install:" + core + ":" + app, nil
}

func grantSimulatorPrivacy(ctx context.Context, tool, udid, app string, run func(context.Context, providers.Command) ([]byte, error)) error {
	if _, err := run(ctx, providers.Command{Tool: tool, Args: []string{"simctl", "privacy", udid, "grant", "all", app}}); err != nil {
		return errors.Join(errors.New("IOS_SIMULATOR_PRIVACY_GRANT_UNCONFIRMED"), err)
	}
	return nil
}

func physicalInstallArgs(udid, bundle string) []string {
	return []string{"devicectl", "device", "install", "app", "--device", udid, bundle, "--json-output", "/dev/stdout"}
}

// A complete storage preflight refusal is terminal for this exact install.
// Other CoreDevice install errors can occur after side effects.
func physicalInstallStorageFailure(args []string, bundle string, stdout, stderr []byte) *providers.AppTerminalError {
	type installError struct {
		Domain   string
		Code     int
		UserInfo struct {
			NSURL                       struct{ URL string }
			FunctionName                struct{ String string }
			AdditionalDiskSpaceRequired struct{ Int int64 }
			TotalDiskSpaceRequired      struct{ Int int64 }
			NSUnderlyingError           struct{ Error *installError }
		}
	}
	var receipt struct {
		Info struct {
			Outcome, CommandType string
			Arguments            []string
		}
		Error installError
	}
	if contracts.DecodeJSON(stdout, &receipt) != nil || receipt.Info.Outcome != "failed" ||
		receipt.Info.CommandType != "devicectl.device.install.app" || !slices.Equal(receipt.Info.Arguments, args) ||
		receipt.Error.Domain != "com.apple.dt.CoreDeviceError" || receipt.Error.Code != 3002 {
		return nil
	}
	source, err := physicalFilePath(receipt.Error.UserInfo.NSURL.URL)
	stream := receipt.Error.UserInfo.NSUnderlyingError.Error
	if err != nil || source != bundle || stream == nil || stream.Domain != "IXRemoteErrorDomain" || stream.Code != 7 {
		return nil
	}
	preflight := stream.UserInfo.NSUnderlyingError.Error
	if preflight == nil || preflight.Domain != "IXUserPresentableErrorDomain" || preflight.Code != 11 ||
		preflight.UserInfo.FunctionName.String != "IXPreflightWithCacheDelete" ||
		preflight.UserInfo.AdditionalDiskSpaceRequired.Int <= 0 || preflight.UserInfo.TotalDiskSpaceRequired.Int <= 0 {
		return nil
	}
	return &providers.AppTerminalError{Code: "IOS_INSTALL_INSUFFICIENT_STORAGE",
		Proof: "coredevice-install-insufficient-storage:" + digest.Hash(stdout), Stdout: stdout, Stderr: stderr}
}

func (p *Provider) resetBundle(ctx context.Context, d contracts.Device, app, bundle string) (string, error) {
	identity, simulator, err := iosTarget(d)
	if err != nil {
		return "", err
	}
	if simulator {
		if _, err := p.simulator(ctx, d, "uninstall", app); err != nil {
			return "", errors.New("IOS_SIMULATOR_UNINSTALL_UNCONFIRMED")
		}
	} else {
		raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devicectl", "device", "uninstall", "app", "--device", identity, app, "--json-output", "/dev/stdout"}, Timeout: time.Minute})
		if err != nil {
			return "", errors.New("IOS_UNINSTALL_RECEIPT_UNCONFIRMED")
		}
		var receipt struct {
			Info struct {
				Outcome string `json:"outcome"`
			} `json:"info"`
		}
		if contracts.DecodeJSON(raw, &receipt) != nil || receipt.Info.Outcome != "success" {
			return "", errors.New("IOS_UNINSTALL_RECEIPT_UNCONFIRMED")
		}
	}
	found, err := p.installed(ctx, d, app)
	if err != nil || found {
		return "", errors.New("IOS_UNINSTALL_INVENTORY_UNCONFIRMED")
	}
	proof, err := p.installBundle(ctx, d, app, bundle, providers.Run)
	if err != nil {
		return "", err
	}
	return proof + ":keychain-not-cleared", nil
}

func (p *Provider) ExecuteTool(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	if c.Operation != "install" && c.Operation != "reset" {
		return contracts.Receipt{}, errors.New("IOS_TOOL_OPERATION_UNSUPPORTED")
	}
	r := contracts.Receipt{InputID: c.RequestID, Epoch: d.Epoch, SessionID: d.SessionID, Source: "verified_tool_receipt", At: time.Now().UTC().Format(time.RFC3339Nano)}
	reject := func() (contracts.Receipt, error) {
		r.Outcome = "rejected_before_effect"
		r.TerminalBasis = "iOS target or frozen artifact rejected before platform mutation"
		return r, nil
	}
	app, _ := c.Params["app"].(string)
	artifact, _ := c.Params["artifact"].(string)
	if _, _, err := iosTarget(d); err != nil {
		return reject()
	}
	if c.Operation == "reset" {
		if mode, _ := c.Params["mode"].(string); mode != "reinstall" {
			return reject()
		}
	}
	bundle, cleanup, err := unpackIPA(artifact)
	if err != nil {
		return reject()
	}
	defer cleanup()
	if err := p.validateInstallBundle(ctx, d, bundle, app); err != nil {
		return reject()
	}
	var proof string
	if c.Operation == "reset" {
		proof, err = p.resetBundle(ctx, d, app, bundle)
	} else {
		proof, err = p.installBundle(ctx, d, app, bundle, providers.Run)
	}
	if err != nil {
		return r, err
	}
	r.Outcome = "native_settled_ok"
	r.TerminalBasis = proof
	return r, nil
}

func (p *Provider) Reset(ctx context.Context, d contracts.Device, r providers.ResetRequest) (string, error) {
	if r.Mode != "reinstall" || r.App == "" || r.Artifact == "" {
		return "", errors.New("IOS_RESET_REINSTALL_REQUIRES_FROZEN_IPA")
	}
	bundle, cleanup, err := unpackIPA(r.Artifact)
	if err != nil {
		return "", err
	}
	defer cleanup()
	if err := p.validateInstallBundle(ctx, d, bundle, r.App); err != nil {
		return "", err
	}
	return p.resetBundle(ctx, d, r.App, bundle)
}

var _ providers.ToolExecutor = (*Provider)(nil)
