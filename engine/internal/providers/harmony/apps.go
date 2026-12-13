package harmony

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// BMS emits an explicit account header followed by tab-indented bundle IDs.
// Reject diagnostic/help output instead of treating it as an empty inventory.
func parseApps(raw []byte) ([]contracts.InstalledApp, error) {
	apps := []contracts.InstalledApp{}
	seen, header := map[string]bool{}, false
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if appAccountHeader.MatchString(line) {
			if header {
				return nil, errors.New("HARMONY_APP_ACCOUNT_AMBIGUOUS")
			}
			header = true
			continue
		}
		id := strings.TrimSpace(line)
		if !header || !strings.HasPrefix(line, "\t") || !providers.ValidAppID(id) || seen[id] {
			return nil, errors.New("HARMONY_APP_INVENTORY_INVALID")
		}
		seen[id] = true
		apps = append(apps, contracts.InstalledApp{AppID: id})
	}
	if !header {
		return nil, errors.New("HARMONY_APP_INVENTORY_INVALID")
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].AppID < apps[j].AppID })
	return apps, nil
}

func (p *Provider) Apps(ctx context.Context, d contracts.Device) (contracts.AppInventory, error) {
	raw, err := p.shell(ctx, d, []string{"bm", "dump", "-a"})
	if err != nil {
		return contracts.AppInventory{}, err
	}
	apps, err := parseApps(raw)
	if err != nil {
		return contracts.AppInventory{}, err
	}
	return contracts.AppInventory{DeviceID: d.DeviceID, Apps: apps, Scope: "active-account-installed-bundles", Complete: true, Source: "hdc-bundle-manager", ObservedAt: time.Now().UTC().Format(time.RFC3339Nano)}, nil
}

func (p *Provider) AppArtifactIdentity(ctx context.Context, d contracts.Device, file string) (string, error) {
	return hapIdentity(file)
}

func (p *Provider) ExecuteApp(ctx context.Context, d contracts.Device, r providers.AppRequest, commands providers.AppCommands) error {
	if err := providers.ValidateAppRequest(r); err != nil {
		return providers.RejectApp(err)
	}
	if r.Action == "open-url" {
		return providers.RejectApp(errors.New("HARMONY_APP_SCOPED_URL_UNSUPPORTED"))
	}
	if r.Action == "install" {
		if err := p.ValidateInstallArtifact(ctx, d, r.AppID, r.Artifact); err != nil {
			return providers.RejectApp(err)
		}
		installArtifact, cleanup, err := p.signArtifactForInstall(ctx, d, r.Artifact)
		if err != nil {
			return err
		}
		defer cleanup()
		raw, err := commands.Run(ctx, providers.Command{Tool: p.Tool, Args: harmonyInstallArgs(d.DebugTarget, installArtifact), Timeout: 5 * time.Minute})
		if err != nil {
			return err
		}
		if hapInstallFailure(raw) {
			return errors.New("HARMONY_HAP_INSTALL_REJECTED " + strings.TrimSpace(string(raw)))
		}
		return nil
	}
	if r.Action == "uninstall" {
		if _, err := commands.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "uninstall", r.AppID}, Timeout: time.Minute}); err != nil {
			return err
		}
		return nil
	}
	if r.Action == "terminate" {
		return p.terminateApp(ctx, d, r.AppID, commands.Run)
	}
	var shell string
	switch r.Action {
	case "launch":
		if r.Ability == "" || r.Module == "" {
			raw, err := p.shell(ctx, d, []string{"bm", "dump", "-n", r.AppID})
			if err != nil {
				return providers.RejectApp(err)
			}
			targets, err := appInspectionMetadata(raw, r.AppID)
			if err != nil {
				return providers.RejectApp(err)
			}
			if len(targets) == 0 {
				return providers.RejectApp(errors.New("HARMONY_LAUNCH_TARGET_NOT_FOUND"))
			}
			r.Ability, r.Module = targets[0].Ability, targets[0].Module
		}
		var err error
		shell, err = launchShell(r)
		if err != nil {
			return providers.RejectApp(err)
		}
	}
	raw, err := commands.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "shell", shell}, Timeout: time.Minute})
	return launchResult(raw, err)
}

// EnsureAppFresh implements providers.AppFreshness for Harmony. The artifact's
// versionCode is monotonic at build time on this workspace, so versionCode plus
// the entry module name is a deterministic identity proof: equality means the
// bundle already installed on the device is the one this run resolved and the
// transfer is skipped. Any mismatch — including the device carrying a newer
// build — installs this exact artifact over it, because the run's contract is
// the artifact the workspace resolved, not the newest build the device happens
// to carry. Freshening never uninstalls, so the bundle's data survives; only
// the reinstall reset owns the data-clearing semantic.
func (p *Provider) EnsureAppFresh(ctx context.Context, d contracts.Device, appID, artifact string, commands providers.AppCommands) error {
	if err := p.ValidateInstallArtifact(ctx, d, appID, artifact); err != nil {
		return providers.RejectApp(err)
	}
	expected, module, err := hapInstallationIdentity(artifact)
	if err != nil {
		return providers.RejectApp(err)
	}
	present, err := p.bundlePresent(ctx, d, appID)
	if err != nil {
		return err
	}
	if present {
		installed, installedModules, err := p.installedBundleState(ctx, d, appID)
		if err != nil {
			return err
		}
		if _, ok := installedModules[module]; installed == expected && ok {
			return nil
		}
	}
	// Signing is a host-local operation that never touches the device, so it
	// runs before the bundle process is stopped: a signing-material failure
	// leaves the previously installed copy running instead of a half-swapped
	// bundle. This mirrors the executor preparation, where both HAPs are
	// signed before either installation so signing cannot strand the pair.
	installArtifact, cleanup, err := p.signArtifactForInstall(ctx, d, artifact)
	if err != nil {
		return err
	}
	defer cleanup()
	// A cover install does not end the bundle's running process on Harmony,
	// and a stale process keeps the fixed native port, so stop it before
	// swapping the bits underneath it. Terminate is idempotent for an absent
	// or stopped App.
	if err := p.terminateApp(ctx, d, appID, commands.Run); err != nil {
		return err
	}
	// hdc install -r performs a cover install that preserves the bundle's data.
	// Unlike the executor's monotonic versionCode, a workspace artifact can move
	// backward when the operator rebuilds an older commit; OpenHarmony accepts a
	// lower versionCode on cover install only when the signer matches, which is
	// exactly what ValidateInstallArtifact has already admitted.
	raw, err := commands.Run(ctx, providers.Command{Tool: p.Tool, Args: harmonyInstallArgs(d.DebugTarget, installArtifact), Timeout: 5 * time.Minute})
	if err != nil {
		return err
	}
	if hapInstallFailure(raw) {
		return errors.New("HARMONY_HAP_INSTALL_REJECTED " + strings.TrimSpace(string(raw)))
	}
	after, afterModules, err := p.installedBundleState(ctx, d, appID)
	if err != nil {
		return err
	}
	if after != expected {
		return fmt.Errorf("APP_FRESH_VERSION_MISMATCH installed versionCode %d after install, artifact versionCode %d", after, expected)
	}
	if _, ok := afterModules[module]; !ok {
		return fmt.Errorf("APP_FRESH_MODULE_MISSING module %s", module)
	}
	return nil
}

// terminateApp stops the bundle's running process. A reinstall does not end
// the previous test runner on Harmony, and that runner keeps the fixed native
// port: a new runner would serve a stale session.
func (p *Provider) terminateApp(ctx context.Context, d contracts.Device, appID string, run func(context.Context, providers.Command) ([]byte, error)) error {
	words := []string{word("aa"), word("force-stop"), word(appID)}
	raw, err := run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "shell", strings.Join(words, " ")}, Timeout: time.Minute})
	if err == nil && terminateReceiptComplete(raw) {
		// Terminate is idempotent: its end state is the App not running. The
		// platform reports a deterministic error body when the package is absent,
		// which already satisfies that end state; treat only that exact receipt
		// as a completed no-op. Any other output is invalid.
		return nil
	}
	if err != nil || !regexp.MustCompile(`(?m)^force stop process successfully\.\r?$`).Match(raw) {
		return errors.New("HARMONY_APP_TOOL_RECEIPT_INVALID")
	}
	return nil
}

// aa force-stop exits 0 with this exact terminal body when the bundle is not
// installed: the first line is the error prefix and the second line carries
// the deterministic error code before its message. Anything else (a package
// present but refusing, partial output, or an unknown error) stays unconfirmed.
func terminateReceiptComplete(raw []byte) bool {
	lines := strings.Split(strings.TrimRight(string(raw), "\r\n"), "\n")
	return len(lines) >= 2 && strings.TrimRight(lines[0], "\r") == "error: failed to force stop process." &&
		strings.HasPrefix(lines[1], "Error Code:10104002")
}

var abilityComponent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]{0,255}$`)
var appAccountHeader = regexp.MustCompile(`^ID: [0-9]+:$`)

var aaWantKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)
var aaLaunchIdentity = regexp.MustCompile(`^[A-Za-z0-9_.]+$`)
var aaLaunchAbilityName = regexp.MustCompile(`^[A-Za-z0-9_.$]+$`)

// A command with no explicit ability asks the system for this bundle's home
// entry. Quote every argument separately, including empty string parameters.
func abilityStartCommand(app, ability string, parameters map[string]string) (string, error) {
	if !aaLaunchIdentity.MatchString(app) || (ability != "" && !aaLaunchAbilityName.MatchString(ability)) {
		return "", errors.New("HARMONY_LAUNCH_IDENTITY_INVALID")
	}
	args := []string{"aa", "start", "-b", word(app)}
	if ability == "" {
		args = append(args, "-A", "ohos.want.action.home")
	} else {
		args = append(args, "-a", word(ability))
	}
	keys := make([]string, 0, len(parameters))
	for key := range parameters {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := parameters[key]
		// aa parses parameters through getopt and reserves its control keys.
		if !aaWantKey.MatchString(key) || key == "perfCmd" || key == "debugApp" || key == "isDelegatorCall" ||
			strings.HasPrefix(value, "-") || strings.ContainsRune(value, 0) {
			return "", errors.New("HARMONY_LAUNCH_ARGUMENT_UNREPRESENTABLE")
		}
		if value == "" {
			args = append(args, "--psn", word(key))
		} else {
			args = append(args, "--ps", word(key), word(value))
		}
	}
	return strings.Join(args, " "), nil
}

func launchShell(r providers.AppRequest) (string, error) {
	if r.Action != "launch" || !abilityComponent.MatchString(r.Ability) || !abilityComponent.MatchString(r.Module) {
		return "", errors.New("HARMONY_LAUNCH_ABILITY_AND_MODULE_REQUIRED")
	}
	command, err := abilityStartCommand(r.AppID, r.Ability, nil)
	if err != nil {
		return "", err
	}
	return command + " -m " + word(r.Module), nil
}

func launchResult(output []byte, err error) error {
	if err != nil {
		return err
	}
	if strings.ReplaceAll(string(output), "\r\n", "\n") != "start ability successfully.\n" {
		return errors.New("HARMONY_APP_TOOL_RECEIPT_INVALID")
	}
	return nil
}
