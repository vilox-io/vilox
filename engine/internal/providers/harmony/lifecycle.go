package harmony

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// Reset returns the device application to a clean baseline. Harmony supports
// only reinstall: the platform has no pm-clear equivalent for a debug bundle,
// so the honest reset is an uninstall followed by an install of exactly the
// artifact the run resolved. Like the vilox mobile preparation install, the
// outcome is confirmed by inspecting the installed bundle rather than trusting
// the hdc receipt, which reports some rejections on stdout while exiting 0.
func (p *Provider) Reset(ctx context.Context, d contracts.Device, r providers.ResetRequest) error {
	if r.Mode != "reinstall" || r.App == "" || r.Artifact == "" {
		return errors.New("HARMONY_RESET_REINSTALL_REQUIRES_HAP")
	}
	if err := p.ValidateInstallArtifact(ctx, d, r.App, r.Artifact); err != nil {
		return err
	}
	expected, module, err := hapInstallationIdentity(r.Artifact)
	if err != nil {
		return err
	}
	// Signing is a host-local operation that never touches the device, so it
	// completes before anything is uninstalled: a signing-material failure
	// leaves the existing bundle installed rather than stranding the device
	// with the old copy removed and nothing signed to take its place.
	installArtifact, cleanup, err := p.signArtifactForInstall(ctx, d, r.Artifact)
	if err != nil {
		return err
	}
	defer cleanup()
	// A reinstall does not end the bundle's running process on Harmony, and a
	// stale process keeps the fixed native port, so stop it before swapping the
	// bits underneath it. Terminate is idempotent for an absent or stopped App.
	if err := p.terminateApp(ctx, d, r.App, providers.Run); err != nil {
		return err
	}
	// hdc uninstall reports both success and a missing bundle as exit 0, with
	// the difference only in stdout text, so the receipt cannot be trusted.
	// Confirm the terminal state instead: after the command the bundle must be
	// absent, which is exactly what reinstall needs before the fresh install.
	if _, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", d.DebugTarget, "uninstall", r.App}, Timeout: time.Minute}); err != nil {
		return err
	}
	present, err := p.bundlePresent(ctx, d, r.App)
	if err != nil {
		return err
	}
	if present {
		return errors.New("HARMONY_HAP_UNINSTALL_INCOMPLETE")
	}
	raw, err := p.installHAP(ctx, d.DebugTarget, installArtifact)
	if err != nil {
		return err
	}
	if hapInstallFailure(raw) {
		return errors.New("HARMONY_HAP_INSTALL_REJECTED " + strings.TrimSpace(string(raw)))
	}
	installed, installedModules, err := p.installedBundleState(ctx, d, r.App)
	if err != nil {
		return err
	}
	if installed != expected {
		return fmt.Errorf("HARMONY_HAP_INSTALL_VERSION_MISMATCH installed version %d, expected version %d", installed, expected)
	}
	if _, ok := installedModules[module]; !ok {
		return fmt.Errorf("HARMONY_HAP_INSTALL_MODULE_MISSING module %s", module)
	}
	return nil
}

func (p *Provider) installedBundleState(ctx context.Context, d contracts.Device, app string) (int, map[string]int, error) {
	raw, err := p.shell(ctx, d, []string{"bm", "dump", "-n", app})
	if err != nil {
		return 0, nil, err
	}
	return appInspectionInstalled(raw, app)
}

// bundlePresent reports whether bm can dump the bundle. A present bundle
// prints `<appID>:` before its JSON object; an absent one prints an error line
// with no object. Anything else means the inspection output drifted, which is
// a verification failure rather than proof of either state.
func (p *Provider) bundlePresent(ctx context.Context, d contracts.Device, app string) (bool, error) {
	raw, err := p.shell(ctx, d, []string{"bm", "dump", "-n", app})
	if err != nil {
		return false, err
	}
	text := strings.TrimSpace(string(raw))
	if strings.HasPrefix(text, app+":") {
		return true, nil
	}
	if strings.HasPrefix(text, "error:") && !strings.Contains(text, "{") {
		return false, nil
	}
	return false, errors.New("HARMONY_APP_INSPECTION_INVALID")
}
