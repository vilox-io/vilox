package runtimecontrol

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// The login-resident service is intentionally a different artifact from the
// one-shot bootstrap job in process_darwin.go: the bootstrap job is an
// implementation detail of on-demand launch (LaunchOnlyOnce, KeepAlive=false),
// while this file owns ~/Library/LaunchAgents/dev.vilox.serve.plist, a
// login-registered agent that revives an abnormally exited Engine.
//
// These operations run in the local CLI process, never inside the Engine they
// start or stop: uninstall tears the Engine down, so routing this through the
// operator RPC would be suicide by design.
const ServiceLabel = "dev.vilox.serve"

type ServiceState struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Label     string `json:"label,omitempty"`
	PID       int    `json:"pid,omitempty"`
	State     string `json:"state,omitempty"`
	LastExit  string `json:"lastExit,omitempty"`
}

func servicePlistPath() (string, error) {
	home, err := UserHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", ServiceLabel+".plist"), nil
}

func servicePlistData(root, executable string) []byte {
	// KeepAlive on abnormal exit only: an explicit vilox engine stop exits
	// cleanly and must not resurrect. The program is the stable-path real
	// executable so macOS privacy consent survives payload replacement. It
	// runs with no payload flags: the binary resolves active.json itself (the
	// launcher form), so a payload switch never invalidates what launchd
	// starts. ProcessType is Standard, not Background: the Engine is on the
	// request path of interactive work, and Background is throttled on macOS.
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + ServiceLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + plistText(executable) + `</string>
	</array>
	<key>WorkingDirectory</key>
	<string>` + plistText(root) + `</string>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>5</integer>
	<key>ProcessType</key>
	<string>Standard</string>
	<key>Umask</key>
	<integer>63</integer>
	<key>StandardOutPath</key>
	<string>` + plistText(filepath.Join(root, "service.log")) + `</string>
	<key>StandardErrorPath</key>
	<string>` + plistText(filepath.Join(root, "service.log")) + `</string>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>` + plistText(servicePath()) + `</string>
` + serviceExtraEnv() + `
	</dict>
</dict>
</plist>
`)
}

func plistText(text string) string {
	var escaped strings.Builder
	_ = xml.EscapeText(&escaped, []byte(text))
	return escaped.String()
}

func servicePath() string {
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/local/bin:/usr/bin:/bin"
	}
	return path
}

// serviceExtraEnv carries the platform toolchain hints a demand-started
// Engine inherits from its launcher; the service has no launcher, so the
// plist records them at installation.
func serviceExtraEnv() string {
	var out strings.Builder
	for _, name := range launchdToolEnv {
		value, exists := os.LookupEnv(name)
		if !exists {
			continue
		}
		out.WriteString("\t\t<key>" + name + "</key>\n\t\t<string>" + plistText(value) + "</string>\n")
	}
	return strings.TrimRight(out.String(), "\n")
}

// ServiceInstall publishes the stable-path executable as a login-resident
// launchd agent. The executable path is the one publishExecutable owns, so the
// registered program survives payload replacement without plist edits.
func (p Paths) ServiceInstall(ctx context.Context) (ServiceState, error) {
	lock, err := p.Lock(ctx, "bootstrap", true)
	if err != nil {
		return ServiceState{Label: ServiceLabel}, err
	}
	defer lock.Close()
	executable := filepath.Join(p.Root, "Vilox Engine")
	info, err := os.Lstat(executable)
	if os.IsNotExist(err) {
		var active Installed
		if err = p.Read("active", &active); os.IsNotExist(err) {
			return ServiceState{Label: ServiceLabel}, errors.New("RUNTIME_NOT_INSTALLED")
		} else if err != nil {
			return ServiceState{Label: ServiceLabel}, err
		}
		executable, err = p.publishPayloadExecutable(ctx, active.Manifest)
		if err != nil {
			return ServiceState{Label: ServiceLabel}, err
		}
	} else if err != nil {
		return ServiceState{Label: ServiceLabel}, err
	} else if !info.Mode().IsRegular() {
		return ServiceState{Label: ServiceLabel}, errors.New("RUNTIME_EXECUTABLE_TYPE_INVALID")
	}
	path, err := servicePlistPath()
	if err != nil {
		return ServiceState{Label: ServiceLabel}, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return ServiceState{Label: ServiceLabel}, err
	}
	if err = os.WriteFile(path, servicePlistData(p.Root, executable), 0600); err != nil {
		return ServiceState{Label: ServiceLabel}, err
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	// A previous load of the same label is replaced, never stacked.
	_ = exec.CommandContext(ctx, "/bin/launchctl", "bootout", domain+"/"+ServiceLabel).Run()
	if err = exec.CommandContext(ctx, "/bin/launchctl", "bootstrap", domain, path).Run(); err != nil {
		return ServiceState{Label: ServiceLabel}, fmt.Errorf("RUNTIME_SERVICE_START_FAILED: %w", err)
	}
	return p.ServiceStatus(ctx)
}

// ServiceUninstall removes the login registration. bootout also stops the
// running job; that is the intended semantics of uninstalling the service.
func (p Paths) ServiceUninstall(ctx context.Context) (ServiceState, error) {
	path, err := servicePlistPath()
	if err != nil {
		return ServiceState{Label: ServiceLabel}, err
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	output, bootErr := exec.CommandContext(ctx, "/bin/launchctl", "bootout", domain+"/"+ServiceLabel).CombinedOutput()
	if bootErr != nil && !strings.Contains(string(output), "No such process") {
		return ServiceState{Label: ServiceLabel}, fmt.Errorf("RUNTIME_SERVICE_STOP_FAILED: %w", bootErr)
	}
	if err = os.Remove(path); err != nil && !os.IsNotExist(err) {
		return ServiceState{Label: ServiceLabel}, err
	}
	return ServiceState{Label: ServiceLabel}, nil
}

// ServiceStatus reads the install fact from the plist file and the liveness
// fact from launchctl print; the two never substitute for each other.
func (p Paths) ServiceStatus(ctx context.Context) (ServiceState, error) {
	state := ServiceState{Label: ServiceLabel}
	path, err := servicePlistPath()
	if err != nil {
		return state, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return state, nil
		}
		return state, err
	}
	if !info.Mode().IsRegular() {
		return state, errors.New("RUNTIME_SERVICE_PLIST_TYPE_INVALID")
	}
	state.Installed = true
	domain := "gui/" + strconv.Itoa(os.Getuid())
	output, err := exec.CommandContext(ctx, "/bin/launchctl", "print", domain+"/"+ServiceLabel).Output()
	if err != nil {
		// Installed on disk but not loaded: the next login or an explicit
		// reinstall loads it. Not running is the honest answer here.
		state.State = "not loaded"
		return state, nil
	}
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		key, value, ok := strings.Cut(line, " = ")
		if !ok {
			continue
		}
		switch key {
		case "state":
			if state.State == "" {
				state.State = value
			}
		case "pid":
			pid, convErr := strconv.Atoi(strings.TrimSpace(value))
			if convErr == nil && pid > 0 {
				state.PID = pid
			}
		case "last exit code":
			if value != "0" && !strings.HasPrefix(value, "(never") {
				state.LastExit = value
			}
		}
	}
	state.Running = state.State == "running"
	return state, nil
}
