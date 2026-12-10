package ios

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"errors"
	"slices"
	"time"
)

func (p *Provider) installBundle(ctx context.Context, d contracts.Device, app, bundle string, run func(context.Context, providers.Command) ([]byte, error)) error {
	identity, simulator, err := iosTarget(d)
	if err != nil {
		return err
	}
	if simulator {
		if err := providers.VerifyIOSSimulator(ctx, p.Tool, d); err != nil {
			return err
		}
		if _, err := run(ctx, providers.Command{Tool: p.Tool, Args: []string{"simctl", "install", identity, bundle}}); err != nil {
			return platformInstallError("", err)
		}
		return grantSimulatorPrivacy(ctx, p.Tool, identity, app, run)
	}
	// The admitted operation owns the deadline, including package preparation.
	// Do not kill devicectl earlier with a second, adapter-local install timer.
	deadline, ok := ctx.Deadline()
	if !ok {
		return providers.RejectApp(errors.New("IOS_INSTALL_DEADLINE_REQUIRED"))
	}
	if _, err := p.physicalCoreDevice(ctx, identity); err != nil {
		return providers.RejectApp(err)
	}
	args := physicalInstallArgs(identity, bundle)
	if _, err = run(ctx, providers.Command{Tool: p.Tool, Args: args, Timeout: time.Until(deadline)}); err != nil {
		var failure *providers.CommandError
		if errors.As(err, &failure) && failure.ExitCode == 1 && failure.OutputComplete && failure.ContextErr == nil && failure.Signal == nil {
			if terminal := physicalInstallStorageFailure(args, bundle, failure.Stdout, failure.Stderr); terminal != nil {
				return terminal
			}
		}
		return platformInstallError("", err)
	}
	// This command's native completion names the device and installed bundle.
	// A later inventory read cannot strengthen it and must not erase success
	// if that unrelated query disconnects or reaches the operation deadline.
	return nil
}

func grantSimulatorPrivacy(ctx context.Context, tool, udid, app string, run func(context.Context, providers.Command) ([]byte, error)) error {
	if _, err := run(ctx, providers.Command{Tool: tool, Args: []string{"simctl", "privacy", udid, "grant", "all", app}}); err != nil {
		return err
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
	return &providers.AppTerminalError{Code: "IOS_INSTALL_INSUFFICIENT_STORAGE", Stdout: stdout, Stderr: stderr}
}

func (p *Provider) resetBundle(ctx context.Context, d contracts.Device, app, bundle string) error {
	identity, simulator, err := iosTarget(d)
	if err != nil {
		return err
	}
	if simulator {
		if _, err := p.simulator(ctx, d, "uninstall", app); err != nil {
			return err
		}
	} else {
		raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devicectl", "device", "uninstall", "app", "--device", identity, app, "--json-output", "/dev/stdout"}, Timeout: time.Minute})
		if err != nil {
			return err
		}
		var receipt struct {
			Info struct {
				Outcome string `json:"outcome"`
			} `json:"info"`
		}
		if contracts.DecodeJSON(raw, &receipt) != nil || receipt.Info.Outcome != "success" {
			return errors.New("invalid devicectl uninstall receipt")
		}
	}
	return p.installBundle(ctx, d, app, bundle, providers.Run)
}

func (p *Provider) Reset(ctx context.Context, d contracts.Device, r providers.ResetRequest) error {
	if r.Mode != "reinstall" || r.App == "" || r.Artifact == "" {
		return errors.New("IOS_RESET_REINSTALL_REQUIRES_IPA")
	}
	bundle, cleanup, err := artifactBundle(d, r.Artifact)
	if err != nil {
		return err
	}
	defer cleanup()
	if err := p.validateInstallBundle(ctx, d, bundle, r.App); err != nil {
		return err
	}
	return p.resetBundle(ctx, d, r.App, bundle)
}

// EnsureAppFresh implements providers.AppFreshness for iOS. The artifact's
// CFBundleVersion is monotonic at build time on this workspace, so on a
// simulator — where simctl exposes the installed Info.plist — equality is a
// deterministic identity proof and the transfer is skipped. Any mismatch,
// including the device carrying a newer build, installs this exact artifact
// over it: the run's contract is the artifact the workspace resolved, not the
// newest build the device happens to carry.
//
// A physical device has no documented CFBundleVersion channel: devicectl's
// app inventory reports only the marketing version, which is not a build
// fingerprint. Rather than guess from a heuristic, freshening on a physical
// device always runs devicectl's cover install — the platform install is
// idempotent for identical bits and honest for everything else, at the price
// of one transfer per device batch. Freshening never uninstalls, so the App's
// data survives in both cases; only the reinstall reset owns that semantic.
func (p *Provider) EnsureAppFresh(ctx context.Context, d contracts.Device, appID, artifact string, commands providers.AppCommands) error {
	if err := providers.ValidateAppRequest(providers.AppRequest{Action: "install", AppID: appID, Artifact: artifact}); err != nil {
		return providers.RejectApp(err)
	}
	_, simulator, err := iosTarget(d)
	if err != nil {
		return providers.RejectApp(err)
	}
	bundle, cleanup, err := artifactBundle(d, artifact)
	if err != nil {
		return providers.RejectApp(err)
	}
	defer cleanup()
	if err := p.validateInstallBundle(ctx, d, bundle, appID); err != nil {
		return providers.RejectApp(err)
	}
	artifactInfo, err := p.bundleInfo(ctx, bundle)
	if err != nil {
		return providers.RejectApp(err)
	}
	if simulator {
		installed, err := p.simulatorBundleVersion(ctx, d, appID)
		if err != nil {
			return err
		}
		if installed == artifactInfo.Version {
			return nil
		}
	}
	return p.installBundle(ctx, d, appID, bundle, commands.Run)
}

// simulatorBundleVersion reads the installed CFBundleVersion from simctl's
// listapps plist. An absent App is ordinary state and reports an empty
// version; anything else — including a shell or decode failure — is an honest
// error because mistaking an observability failure for absence would silently
// reinstall over a healthy install.
func (p *Provider) simulatorBundleVersion(ctx context.Context, d contracts.Device, appID string) (string, error) {
	raw, err := p.simulator(ctx, d, "listapps")
	if err != nil {
		return "", err
	}
	raw, err = providers.Run(ctx, providers.Command{Tool: p.plistTool, Args: []string{"-convert", "json", "-o", "-", "-"}, Stdin: raw})
	if err != nil {
		return "", err
	}
	var entries map[string]struct {
		ID      string `json:"CFBundleIdentifier"`
		Version string `json:"CFBundleVersion"`
	}
	if contracts.DecodeJSON(raw, &entries) != nil || entries == nil {
		return "", errors.New("invalid iOS simulator App inventory")
	}
	entry, ok := entries[appID]
	if !ok {
		return "", nil
	}
	if entry.ID != appID {
		return "", errors.New("invalid iOS simulator App inventory")
	}
	return entry.Version, nil
}
