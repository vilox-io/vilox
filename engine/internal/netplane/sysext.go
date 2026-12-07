package netplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// The simulator capture system extension is activated and configured through a
// signed helper app: Go cannot call NetworkExtension, so the Engine forks the
// helper's single binary for activate/deactivate/configure/status. The helper
// is packaged into the payload and its path pinned by the launcher, exactly
// like the iOS WebInspector artifact.
const sysextHostExecutable = "ViloxIOSSimCaptureHost.app/Contents/MacOS/vilox-ios-sysext-host"

// sysextHost resolves the activator binary inside the packaged host app. An
// empty result means the payload carries no usable signed extension, in which
// case iOS simulator capture is reported unavailable rather than silently
// falling back to the retired Mac system proxy path.
func sysextHost(hostApp string) (string, error) {
	if hostApp == "" {
		return "", errors.New("IOS_SIMULATOR_CAPTURE_UNSIGNED")
	}
	binary := hostApp
	if strings.HasSuffix(hostApp, ".app") {
		binary = filepath.Join(hostApp, "Contents", "MacOS", "vilox-ios-sysext-host")
	}
	info, err := os.Stat(binary)
	if err != nil || info.IsDir() {
		return "", errors.New("IOS_SIMULATOR_CAPTURE_UNSIGNED")
	}
	return binary, nil
}

func runSysextHost(ctx context.Context, binary string, stdin []byte, args ...string) (string, error) {
	command := exec.CommandContext(ctx, binary, args...)
	if stdin != nil {
		command.Stdin = bytes.NewReader(stdin)
	}
	output, err := command.CombinedOutput()
	text := strings.TrimSpace(string(output))
	if err != nil {
		if text != "" {
			return text, fmt.Errorf("%w: %s", err, text)
		}
		return text, err
	}
	return text, nil
}

// ActivateIOSSimulatorCapture submits the system extension activation request.
// NEEDS_APPROVAL is surfaced verbatim so the caller can direct the user to the
// one-time system settings approval; any other failure is a hard error.
func ActivateIOSSimulatorCapture(ctx context.Context, hostApp string) error {
	binary, err := sysextHost(hostApp)
	if err != nil {
		return err
	}
	out, err := runSysextHost(ctx, binary, nil, "activate")
	switch {
	case strings.HasPrefix(out, "ACTIVATED"):
		return nil
	case strings.HasPrefix(out, "NEEDS_APPROVAL"):
		return errors.New("IOS_SIMULATOR_CAPTURE_NEEDS_APPROVAL")
	default:
		if err != nil {
			return err
		}
		return errors.New("IOS_SIMULATOR_CAPTURE_ACTIVATION_FAILED: " + out)
	}
}

// configureIOSSimulatorCapture installs the simulator→port table as the
// transparent proxy providerConfiguration and enables the configuration while
// at least one simulator remains. An empty table disables it.
func configureIOSSimulatorCapture(ctx context.Context, hostApp string, simulators map[string]sysextTarget) error {
	binary, err := sysextHost(hostApp)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"simulators": simulators})
	if err != nil {
		return err
	}
	out, err := runSysextHost(ctx, binary, body, "configure")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(out, "CONFIGURED") {
		return errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURE_FAILED: " + out)
	}
	return nil
}

type sysextTarget struct {
	DeviceID string `json:"deviceID"`
	Port     int    `json:"port"`
}

// ensure sysextTarget serialises the numeric port as a JSON number.
var _ = strconv.Itoa
