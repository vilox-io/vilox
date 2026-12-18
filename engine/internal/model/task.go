package model

import "context"

// GenerateJSON asks the workspace's configured generation model for a JSON
// answer. Task planning and case authoring use it; runtime execution never
// calls the model except for an explicit visual agent.check.
func (g *Gateway) GenerateJSON(ctx context.Context, workspace, owner, system, prompt string) ([]byte, error) {
	return g.structuredJSON(ctx, workspace, owner, GenerateCapability, jsonObjectResponseFormat, system, prompt)
}

type capabilityKey struct{}

func capabilityFromContext(ctx context.Context) string {
	if capability, ok := ctx.Value(capabilityKey{}).(string); ok {
		return capability
	}
	return VisionCapability
}

// GenerateActionJSON returns an agentloop Action envelope from the generation
// capability and uses the supplied strict Action schema where the protocol
// supports it.
func (g *Gateway) GenerateActionJSON(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
	return g.structuredJSON(ctx, workspace, owner, GenerateCapability, actionResponseFormat(schema), system, prompt)
}

// DecideActionJSON returns an agentloop Action envelope from the decide
// capability and uses the supplied strict Action schema where the protocol
// supports it.
func (g *Gateway) DecideActionJSON(ctx context.Context, workspace, owner, system, prompt string, schema map[string]any) ([]byte, error) {
	return g.structuredJSON(ctx, workspace, owner, DecideCapability, actionResponseFormat(schema), system, prompt)
}

func (g *Gateway) structuredJSON(ctx context.Context, workspace, owner, capability string, format responseFormat, system, prompt string) ([]byte, error) {
	config, err := g.Start(ctx, workspace, capability)
	if err != nil {
		return nil, err
	}
	return g.call(context.WithValue(ctx, capabilityKey{}, capability), workspace, owner, config, format, system, prompt, nil, nil)
}
