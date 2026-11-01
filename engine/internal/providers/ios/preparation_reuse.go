package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"slices"
)

// xctestrun descriptors commonly remain byte-identical across native builds.
// Reuse therefore includes the exact product graph frozen at preparation, not
// just the descriptor. This work is only needed for an explicitly supplied build.
func (p *Provider) PreparationArtifactsMatch(ctx context.Context, record contracts.PreparationRecord, requested providers.Preparation) (bool, error) {
	match, err := p.PlatformProvider.PreparationArtifactsMatch(ctx, record, requested)
	if err != nil || requested.Artifact == "" {
		return match, err
	}
	document, err := p.readTestRun(ctx, requested.Artifact)
	if err != nil {
		return false, err
	}
	if err := configureTestRun(document, requested.Artifact, ""); err != nil {
		return false, err
	}
	actual, err := providers.TestProductPlan(requested.Artifact, document)
	if err != nil {
		return false, err
	}
	if !match {
		return false, nil
	}
	expected, err := providers.PreparedTestProducts(record)
	if err != nil {
		return false, err
	}
	return slices.Equal(actual, expected), nil
}
