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

func (p *Provider) preparationInstall(ctx context.Context, r contracts.PreparationRecord, _ int, transport *lifecycleTransport) (providers.PreparationResult, error) {
	snapshot := providers.BindingString(r, "artifactSnapshot")
	if hash, err := providers.ArtifactHash(snapshot); err != nil || hash != providers.Parameter(r, "artifactHash") {
		return providers.PreparationResult{}, errors.New("PREPARATION_SNAPSHOT_CHANGED")
	}
	info, err := os.Stat(snapshot)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	if info.Size() > 128<<20 {
		return providers.PreparationResult{}, errors.New("ANDROID_EXECUTOR_APK_SIZE_LIMIT")
	}
	user := providers.BindingString(r, "androidUserId")
	out, err := transport.run(ctx, []string{"install", "-r", "--user", user, snapshot}, 2*time.Minute)
	if err != nil {
		return providers.PreparationResult{}, &providers.PrepareError{Code: "ANDROID_INSTALL_UNCONFIRMED", Cause: err}
	}
	if !installSucceeded(out) {
		return providers.PreparationResult{}, &providers.PrepareError{Code: "ANDROID_INSTALL_UNCONFIRMED", Cause: errors.New(strings.TrimSpace(string(out)))}
	}
	if err = verifyMobileArtifact(ctx, r, transport); err != nil {
		return providers.PreparationResult{}, err
	}
	return providers.PreparationResult{Binding: map[string]any{"installedArtifactHash": providers.Parameter(r, "artifactHash")}}, nil
}
