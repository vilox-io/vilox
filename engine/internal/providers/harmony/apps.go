package harmony

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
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
		if regexp.MustCompile(`^ID: [0-9]+:$`).MatchString(line) {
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

// InterpretAppFailure reads only the original request, command and captured
// bytes. The source owner established frozen identity before dispatch and proves
// process closure and complete capture; the package need not still exist here.
func (p *Provider) InterpretAppFailure(d contracts.Device, r providers.AppRequest, c providers.Command, stdout, stderr []byte) (*providers.AppTerminalError, error) {
	if r.Action == "launch" {
		return p.interpretLaunchFailure(d, r, c, stdout, stderr)
	}
	expected := strings.TrimPrefix(d.PlatformIdentityRef, "harmony:")
	if r.Action != "install" || providers.ValidateAppRequest(r) != nil || d.Platform != "harmony" || d.PlatformIdentityRef != "harmony:"+expected || !hardwareUDID.MatchString(expected) || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n\x00") || r.Artifact == "" || !filepath.IsAbs(r.Artifact) || filepath.Clean(r.Artifact) != r.Artifact || c.Tool != p.Tool || len(c.Stdin) != 0 || !slices.Equal(c.Args, harmonyInstallArgs(d.DebugTarget, r.Artifact)) {
		return nil, errors.New("HARMONY_INSTALL_RECEIPT_BINDING_MISMATCH")
	}
	if failure := installFailure(stdout, stderr, r.AppID, r.Artifact); failure != nil {
		return failure, nil
	}
	return nil, errors.New("HARMONY_INSTALL_NOT_TERMINAL")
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
		return p.executeInstallationApp(ctx, d, r, commands)
	}
	var args []string
	var expected string
	var shell string
	switch r.Action {
	case "uninstall":
		args, expected = []string{"bm", "uninstall", "-n", r.AppID}, "uninstall bundle successfully."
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
		if err := launchResult(raw, err, r); err != nil {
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
