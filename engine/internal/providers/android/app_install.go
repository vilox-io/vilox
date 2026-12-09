package android

import (
	"context"
	"errors"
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
	out, err := commands.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    append([]string{"-t", id}, androidAppInstallArgs(user, r.Artifact)...),
		Timeout: 2 * time.Minute,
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
