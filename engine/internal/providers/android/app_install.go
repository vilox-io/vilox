package android

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (p *Provider) installApp(ctx context.Context, d contracts.Device, r providers.AppRequest, t *lifecycleTransport, commands providers.AppCommands, user string) (string, error) {
	if err := p.ValidateInstallArtifact(ctx, d, r.AppID, r.Artifact); err != nil {
		return "", providers.RejectApp(err)
	}
	info, err := os.Stat(r.Artifact)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 2<<30 {
		return "", providers.RejectApp(errors.New("APP_ARTIFACT_TYPE_OR_BUDGET"))
	}
	out, err := commands.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    append([]string{"-t", t.id}, androidAppInstallArgs(user, r.Artifact)...),
		Timeout: 2 * time.Minute,
	})
	if err != nil {
		return "", errors.Join(errors.New("ANDROID_INSTALL_UNCONFIRMED"), err)
	}
	if !installSucceeded(out) {
		return "", errors.New("ANDROID_INSTALL_UNCONFIRMED: " + strings.TrimSpace(string(out)))
	}
	return "adb-install:" + r.AppID + ":" + sha(out), nil
}

func androidAppInstallArgs(user, artifact string) []string {
	return []string{"install", "-r", "--user", user, "-g", artifact}
}

func androidAppReinstallArgs(user, artifact string) []string {
	return []string{"install", "--user", user, "-g", artifact}
}
