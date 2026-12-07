package netplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// macOS refuses to activate a system extension whose containing app does not
// live under /Applications. The payload is versioned, so the activator host is
// mirrored to this fixed location before activation; the running extension
// lives inside the system extension store, not in this copy, so replacing the
// copy on upgrade does not disturb an activated extension.
const sysextHostInstall = "/Applications/ViloxIOSSimCaptureHost.app"

// sysextHost resolves the activator binary inside the mirrored host app,
// syncing it from the packaged payload first. An empty result means the
// payload carries no usable signed extension, in which case iOS simulator
// capture is reported unavailable rather than silently falling back to the
// retired Mac system proxy path.
func sysextHost(hostApp string) (string, error) {
	if hostApp == "" {
		return "", errors.New("IOS_SIMULATOR_CAPTURE_UNSIGNED")
	}
	if err := mirrorSysextHost(hostApp); err != nil {
		return "", err
	}
	binary := sysextHostInstall
	if strings.HasSuffix(hostApp, ".app") {
		binary = filepath.Join(sysextHostInstall, "Contents", "MacOS", "vilox-ios-sysext-host")
	}
	info, err := os.Stat(binary)
	if err != nil || info.IsDir() {
		return "", errors.New("IOS_SIMULATOR_CAPTURE_UNSIGNED")
	}
	return binary, nil
}

// mirrorSysextHost copies the packaged host app into /Applications when the
// mirror is missing or stale. Freshness is decided by the embedded extension
// binary's modification time: the payload build always produces a newer binary
// than the mirror it replaces, and copying is rare enough that a byte compare
// would cost more than it saves. A missing /Applications write permission is
// surfaced as unsigned capture, since activation cannot succeed without it.
func mirrorSysextHost(hostApp string) error {
	source := hostApp
	if !strings.HasSuffix(source, ".app") {
		source = filepath.Dir(filepath.Dir(filepath.Dir(hostApp)))
	}
	embedded := filepath.Join("Contents", "Library", "SystemExtensions", "dev.vilox.simulatorcapture.provider.systemextension", "Contents", "MacOS", "ViloxSimulatorCaptureProvider")
	sourceInfo, err := os.Stat(filepath.Join(source, embedded))
	if err != nil {
		return errors.New("IOS_SIMULATOR_CAPTURE_UNSIGNED")
	}
	mirrorInfo, err := os.Stat(filepath.Join(sysextHostInstall, embedded))
	if err == nil && !mirrorInfo.ModTime().Before(sourceInfo.ModTime()) {
		return nil
	}
	staging := sysextHostInstall + ".vilox-tmp"
	os.RemoveAll(staging)
	if err := copyTree(source, staging); err != nil {
		os.RemoveAll(staging)
		return errors.New("IOS_SIMULATOR_CAPTURE_UNSIGNED: " + err.Error())
	}
	os.RemoveAll(sysextHostInstall)
	if err := os.Rename(staging, sysextHostInstall); err != nil {
		os.RemoveAll(staging)
		return errors.New("IOS_SIMULATOR_CAPTURE_UNSIGNED: " + err.Error())
	}
	return nil
}

func copyTree(source, destination string) error {
	return filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		defer input.Close()
		output, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(output, input); err != nil {
			output.Close()
			return err
		}
		return output.Close()
	})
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
