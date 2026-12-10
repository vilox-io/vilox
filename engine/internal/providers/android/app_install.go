package android

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func (p *Provider) installApp(ctx context.Context, d contracts.Device, r providers.AppRequest, t *lifecycleTransport, commands providers.AppCommands, user string) error {
	if err := p.ValidateInstallArtifact(ctx, d, r.AppID, r.Artifact); err != nil {
		return providers.RejectApp(err)
	}
	info, err := os.Stat(r.Artifact)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 2<<30 {
		return providers.RejectApp(errors.New("APP_ARTIFACT_TYPE_OR_BUDGET"))
	}
	id, err := t.currentID(ctx)
	if err != nil {
		return err
	}
	out, err := runInstallWithAutoAccept(ctx, t, func() ([]byte, error) {
		return commands.Run(ctx, providers.Command{
			Tool:    p.Tool,
			Args:    append([]string{"-t", id}, androidAppInstallArgs(user, r.Artifact)...),
			Timeout: 2 * time.Minute,
		})
	})
	if err != nil {
		return err
	}
	if !installSucceeded(out) {
		return errors.New(strings.TrimSpace(string(out)))
	}
	return nil
}

func androidAppInstallArgs(user, artifact string) []string {
	return []string{"install", "-r", "--user", user, "-g", artifact}
}

func androidAppReinstallArgs(user, artifact string) []string {
	return []string{"install", "--user", user, "-g", artifact}
}

// EnsureAppFresh implements providers.AppFreshness for Android. The artifact's
// versionCode is monotonic at build time on this workspace, so equality is a
// deterministic identity proof: the package already installed on the device
// is byte-equivalent for the purpose of a run and the transfer is skipped.
// Any mismatch — including the device carrying a newer build — installs this
// exact artifact over it, because the run's contract is the artifact the
// workspace resolved, not the newest build the device happens to carry.
// Freshening never uninstalls, so the installed copy's data survives; only
// the reinstall reset owns the data-clearing semantic.
func (p *Provider) EnsureAppFresh(ctx context.Context, d contracts.Device, appID, artifact string, commands providers.AppCommands) error {
	if err := p.ValidateInstallArtifact(ctx, d, appID, artifact); err != nil {
		return providers.RejectApp(err)
	}
	info, err := os.Stat(artifact)
	if err != nil || !info.Mode().IsRegular() {
		return providers.RejectApp(errors.New("APP_ARTIFACT_TYPE_OR_BUDGET"))
	}
	t, err := p.pinTransport(ctx, d)
	if err != nil {
		return providers.RejectApp(err)
	}
	user, err := p.currentUser(ctx, t)
	if err != nil {
		return providers.RejectApp(err)
	}
	artifactVersion, err := androidAPKVersionCode(artifact)
	if err != nil {
		return providers.RejectApp(err)
	}
	installed, err := androidInstalledVersionCode(ctx, t, appID)
	if err != nil {
		return err
	}
	if installed == artifactVersion {
		return nil
	}
	id, err := t.currentID(ctx)
	if err != nil {
		return err
	}
	out, err := runInstallWithAutoAccept(ctx, t, func() ([]byte, error) {
		return commands.Run(ctx, providers.Command{
			Tool:    p.Tool,
			Args:    append([]string{"-t", id}, androidAppInstallArgs(user, artifact)...),
			Timeout: 2 * time.Minute,
		})
	})
	if err != nil {
		return err
	}
	if !installSucceeded(out) {
		return fmt.Errorf("APP_FRESH_INSTALL_REJECTED %s", strings.TrimSpace(string(out)))
	}
	// The adb receipt is a transfer acknowledgement, not a version proof.
	// Re-read the installed versionCode so a partial or stale package-manager
	// state cannot be mistaken for the artifact the run resolved.
	after, err := androidInstalledVersionCode(ctx, t, appID)
	if err != nil {
		return err
	}
	if after != artifactVersion {
		return fmt.Errorf("APP_FRESH_VERSION_MISMATCH installed versionCode %d after install, artifact versionCode %d", after, artifactVersion)
	}
	return nil
}
