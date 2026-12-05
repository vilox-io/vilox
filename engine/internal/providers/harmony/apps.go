package harmony

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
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

func (p *Provider) ExecuteApp(ctx context.Context, d contracts.Device, r providers.AppRequest, commands providers.AppCommands) (string, error) {
	if err := providers.ValidateAppRequest(r); err != nil {
		return "", providers.RejectApp(err)
	}
	if r.Action == "open-url" {
		return "", providers.RejectApp(errors.New("HARMONY_APP_SCOPED_URL_UNSUPPORTED"))
	}
	if r.Action == "install" {
		if err := p.ValidateInstallArtifact(ctx, d, r.AppID, r.Artifact); err != nil {
			return "", providers.RejectApp(err)
		}
		raw, err := commands.Run(ctx, providers.Command{Tool: p.Tool, Args: harmonyInstallArgs(d.DebugTarget, r.Artifact), Timeout: 5 * time.Minute})
		if err != nil {
			return "", err
		}
		return "hdc-install:" + r.AppID + ":" + digest.Hash(raw), nil
	}
	if r.Action == "uninstall" {
		raw, err := commands.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "uninstall", r.AppID}, Timeout: time.Minute})
		if err != nil {
			return "", err
		}
		return "hdc-uninstall:" + r.AppID + ":" + digest.Hash(raw), nil
	}
	var args []string
	var expected string
	var shell string
	switch r.Action {
	case "terminate":
		args, expected = []string{"aa", "force-stop", r.AppID}, "force stop process successfully."
	case "launch":
		if r.Ability == "" || r.Module == "" {
			raw, err := p.shell(ctx, d, []string{"bm", "dump", "-n", r.AppID})
			if err != nil {
				return "", providers.RejectApp(err)
			}
			_, targets, err := appInspectionMetadata(raw, r.AppID)
			if err != nil {
				return "", providers.RejectApp(err)
			}
			if len(targets) == 0 {
				return "", providers.RejectApp(errors.New("HARMONY_LAUNCH_TARGET_NOT_FOUND"))
			}
			r.Ability, r.Module = targets[0].Ability, targets[0].Module
		}
		var err error
		shell, err = launchShell(r)
		if err != nil {
			return "", providers.RejectApp(err)
		}
	}
	if shell == "" {
		words := make([]string, len(args))
		for i, arg := range args {
			words[i] = word(arg)
		}
		shell = strings.Join(words, " ")
	}
	raw, err := commands.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "shell", shell}, Timeout: time.Minute})
	if r.Action == "launch" {
		if err := launchResult(raw, err); err != nil {
			return "", err
		}
	} else if r.Action == "terminate" && err == nil && terminateReceiptComplete(raw) {
		// Terminate is idempotent: its end state is the App not running. The
		// platform reports a deterministic error body when the package is absent,
		// which already satisfies that end state; treat only that exact receipt
		// as a completed no-op. Any other output is invalid.
	} else if err != nil || !regexp.MustCompile(`(?m)^`+regexp.QuoteMeta(expected)+`\r?$`).Match(raw) {
		return "", errors.New("HARMONY_APP_TOOL_RECEIPT_INVALID")
	}
	return "hdc-" + r.Action + ":" + r.AppID + ":" + digest.Hash(raw), nil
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

func launchShell(r providers.AppRequest) (string, error) {
	if r.Action != "launch" || !abilityComponent.MatchString(r.Ability) || !abilityComponent.MatchString(r.Module) {
		return "", errors.New("HARMONY_LAUNCH_ABILITY_AND_MODULE_REQUIRED")
	}
	args := []string{"aa", "start", "-b", r.AppID, "-a", r.Ability, "-m", r.Module}
	for i, arg := range args {
		args[i] = word(arg)
	}
	return strings.Join(args, " "), nil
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
