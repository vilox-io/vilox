package android

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func parseApps(raw []byte) ([]contracts.InstalledApp, error) {
	apps := []contracts.InstalledApp{}
	seen := map[string]bool{}
	// Android's platform package is named "android". Inventory must include
	// it even though user-app install/launch validation requires dotted IDs.
	inventoryID := regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)*$`)
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		id := strings.TrimPrefix(strings.TrimSpace(line), "package:")
		if !strings.HasPrefix(strings.TrimSpace(line), "package:") || !inventoryID.MatchString(id) || seen[id] {
			return nil, errors.New("ANDROID_APP_INVENTORY_UNCONFIRMED")
		}
		seen[id] = true
		apps = append(apps, contracts.InstalledApp{AppID: id})
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].AppID < apps[j].AppID })
	return apps, nil
}

func (p *Provider) Apps(ctx context.Context, d contracts.Device) (contracts.AppInventory, error) {
	t, err := p.pinTransport(ctx, d, "")
	if err != nil {
		return contracts.AppInventory{}, err
	}
	raw, err := t.shell(ctx, []string{"pm", "list", "packages", "--user", "current"})
	if err != nil {
		return contracts.AppInventory{}, err
	}
	apps, err := parseApps(raw)
	if err != nil {
		return contracts.AppInventory{}, err
	}
	if err = t.verify(ctx); err != nil {
		return contracts.AppInventory{}, err
	}
	return contracts.AppInventory{DeviceID: d.DeviceID, Apps: apps, Scope: "current-user-installed-packages", Complete: true, Source: "adb-package-manager", ObservedAt: time.Now().UTC().Format(time.RFC3339Nano)}, nil
}

func (p *Provider) AppArtifactIdentity(ctx context.Context, d contracts.Device, file string) (string, error) {
	aapt, err := androidTool("aapt2")
	if err != nil {
		return "", err
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: aapt, Args: []string{"dump", "badging", file}})
	if err != nil {
		return "", err
	}
	matches := regexp.MustCompile(`(?m)^package: name='([^']+)'`).FindAllSubmatch(raw, -1)
	if len(matches) != 1 || !packageID.MatchString(string(matches[0][1])) {
		return "", errors.New("APK_PACKAGE_IDENTITY_UNCONFIRMED")
	}
	id := string(matches[0][1])
	return id, nil
}

func (p *Provider) ExecuteApp(ctx context.Context, d contracts.Device, r providers.AppRequest, commands providers.AppCommands) (string, error) {
	if err := providers.ValidateAppRequest(r); err != nil {
		return "", providers.RejectApp(err)
	}
	t, err := p.pinTransport(ctx, d, "")
	if err != nil {
		return "", providers.RejectApp(err)
	}
	boot, err := transportBoot(ctx, t)
	if err != nil {
		return "", providers.RejectApp(err)
	}
	t.boot = boot
	user, err := p.currentUser(ctx, t)
	if err != nil {
		return "", providers.RejectApp(err)
	}
	if err = commands.Transaction("android-device-context", map[string]string{"hardware": t.identity, "boot": boot, "userId": user, "transportId": t.id, "debugTarget": t.target}); err != nil {
		return "", err
	}
	var args []string
	switch r.Action {
	case "install":
		return p.installApp(ctx, d, r, t, commands, user)
	case "uninstall":
		args = []string{"pm", "uninstall", "--user", user, r.AppID}
	case "terminate":
		args = []string{"am", "force-stop", "--user", user, r.AppID}
	case "open-url":
		args = openURLArgs(user, r)
	case "launch":
		raw, err := t.shell(ctx, []string{"cmd", "package", "resolve-activity", "--brief", "--user", user,
			"-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER", "-p", r.AppID})
		if err != nil {
			return "", providers.RejectApp(err)
		}
		component := ""
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, r.AppID+"/") && regexp.MustCompile(`^[A-Za-z0-9_.$]+/[A-Za-z0-9_.$]+$`).MatchString(line) {
				if component != "" {
					return "", providers.RejectApp(errors.New("ANDROID_LAUNCH_COMPONENT_AMBIGUOUS"))
				}
				component = line
			}
		}
		if component == "" {
			return "", providers.RejectApp(errors.New("ANDROID_APP_NOT_LAUNCHABLE"))
		}
		// Preserve the Home launcher intent, including task-reset semantics.
		// A component-only start changes the Intent received by the App.
		args = []string{"am", "start", "-W", "--user", user, "-a", "android.intent.action.MAIN",
			"-c", "android.intent.category.LAUNCHER", "-f", "0x10200000", "-n", component}
	}
	command := appShellCommand(t, args, 30*time.Second)
	raw, err := commands.Run(ctx, command)
	if err != nil {
		var platformErr *providers.CommandError
		if r.Action == "open-url" && errors.As(err, &platformErr) && platformErr.ContextErr == nil &&
			platformErr.Signal == nil && platformErr.ExitCode == 1 && platformErr.OutputComplete {
			if terminal, _ := p.InterpretAppFailure(d, r, command, platformErr.Stdout, platformErr.Stderr); terminal != nil {
				return "", terminal
			}
		}
		return "", err
	}
	if r.Action == "uninstall" && strings.TrimSpace(string(raw)) != "Success" || r.Action == "terminate" && strings.TrimSpace(string(raw)) != "" || (r.Action == "launch" || r.Action == "open-url") && !strings.Contains(string(raw), "Status: ok") {
		return "", errors.New("ANDROID_APP_TOOL_RECEIPT_UNCONFIRMED")
	}
	// After am start returns "Status: ok", verify the app actually reached foreground.
	// This is a launch-time confirmation, not a runtime behavior change.
	if r.Action == "launch" {
		foregroundConfirmed := false
		for attempt := 0; attempt < 10; attempt++ {
			time.Sleep(500 * time.Millisecond)
			dump, dumpErr := t.shell(ctx, []string{"dumpsys", "activity", "activities"})
			if dumpErr != nil {
				continue
			}
			// mResumedActivity or topResumedActivity contains the foreground component
			if strings.Contains(string(dump), r.AppID+"/") {
				foregroundConfirmed = true
				break
			}
		}
		if !foregroundConfirmed {
			return "", errors.New("ANDROID_APP_LAUNCH_NOT_FOREGROUND")
		}
	}
	if err := t.verify(ctx); err != nil {
		return "", err
	}
	return "adb-" + r.Action + ":" + r.AppID + ":" + sha(raw), nil
}

func openURLArgs(user string, r providers.AppRequest) []string {
	return []string{"am", "start", "-W", "--user", user, "-a", "android.intent.action.VIEW", "-d", r.URL, "-p", r.AppID}
}

var openURLUser = regexp.MustCompile(`^'am' 'start' '-W' '--user' '([0-9]+)' `)
var openURLIntent = regexp.MustCompile(`^Intent \{ act=android\.intent\.action\.VIEW dat=([^[:space:]{}]+) pkg=([a-zA-Z0-9_.-]+) \}$`)

// The package-bound ActivityManager response can positively reject the exact
// open before starting an Activity. A generic adb exit code cannot.
func (p *Provider) InterpretAppFailure(d contracts.Device, r providers.AppRequest, c providers.Command, stdout, stderr []byte) (*providers.AppTerminalError, error) {
	if d.Platform != "android" || r.Action != "open-url" || providers.ValidateAppRequest(r) != nil ||
		c.Tool != p.Tool || len(c.Args) != 4 || c.Args[0] != "-t" || c.Args[2] != "shell" || len(c.Stdin) != 0 {
		return nil, errors.New("ANDROID_APP_OPEN_URL_RECEIPT_BINDING_MISMATCH")
	}
	user := openURLUser.FindStringSubmatch(c.Args[3])
	if len(user) != 2 || !slices.Equal(c.Args, appShellCommand(&lifecycleTransport{provider: p, id: c.Args[1]}, openURLArgs(user[1], r), 0).Args) {
		return nil, errors.New("ANDROID_APP_OPEN_URL_RECEIPT_BINDING_MISMATCH")
	}
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(stdout), "\r\n", "\n"), "\n"), "\n")
	if len(stderr) != 0 || len(lines) != 2 || !strings.HasPrefix(lines[0], "Starting: ") {
		return nil, errors.New("ANDROID_APP_OPEN_URL_RECEIPT_UNCONFIRMED")
	}
	intent := openURLIntent.FindStringSubmatch(strings.TrimPrefix(lines[0], "Starting: "))
	if len(intent) != 3 || intent[2] != r.AppID || lines[1] != "Error: Activity not started, unable to resolve Intent { act=android.intent.action.VIEW dat="+intent[1]+" flg=0x10000000 pkg="+r.AppID+" }" {
		return nil, errors.New("ANDROID_APP_OPEN_URL_RECEIPT_UNCONFIRMED")
	}
	return &providers.AppTerminalError{Code: "ANDROID_APP_URL_NOT_RESOLVED", Proof: "adb-open-url-refusal:" + r.AppID + ":" + sha(stdout), Stdout: stdout, Stderr: stderr}, nil
}
