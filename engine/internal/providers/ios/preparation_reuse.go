package ios

import (
	"context"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// Reuse requires the prepared Runner to still be installed with the same
// CFBundleVersion as the package now being requested.
func (p *Provider) PreparationArtifactsMatch(ctx context.Context, record contracts.PreparationRecord, requested providers.Preparation) (bool, error) {
	if requested.Artifact == "" {
		return true, nil
	}
	_, runner, err := p.runnerBundle(ctx, requested.Artifact)
	if err != nil {
		return false, err
	}
	inventory, err := p.Apps(ctx, record.BaseDevice)
	if err != nil {
		return false, err
	}
	for _, app := range inventory.Apps {
		if app.AppID != runnerBundleID {
			continue
		}
		return app.Version != "" && app.Version == runner.Version, nil
	}
	return false, nil
}
