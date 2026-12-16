package model

import "context"

// GenerateJSON asks the workspace's configured generation model for a JSON
// answer. Task planning and case authoring use it; runtime execution never
// calls the model except for an explicit visual agent.check.
func (g *Gateway) GenerateJSON(ctx context.Context, workspace, owner, system, prompt string) ([]byte, error) {
	return g.structuredJSON(ctx, workspace, owner, GenerateCapability, system, prompt)
}

type capabilityKey struct{}

func capabilityFromContext(ctx context.Context) string {
	if capability, ok := ctx.Value(capabilityKey{}).(string); ok {
		return capability
	}
	return VisionCapability
}

func (g *Gateway) DecideJSON(ctx context.Context, workspace, owner, system, prompt string) ([]byte, error) {
	return g.structuredJSON(ctx, workspace, owner, DecideCapability, system, prompt)
}

func (g *Gateway) structuredJSON(ctx context.Context, workspace, owner, capability, system, prompt string) ([]byte, error) {
	config, err := g.Start(ctx, workspace, capability)
	if err != nil {
		return nil, err
	}
	return g.call(context.WithValue(ctx, capabilityKey{}, capability), workspace, owner, config, system, prompt, nil, nil)
}
