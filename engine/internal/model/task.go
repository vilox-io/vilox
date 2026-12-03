package model

import "context"

// GenerateJSON asks the workspace's configured generation model for a JSON
// answer. Task planning and case authoring use it; runtime execution never
// calls the model except for an explicit visual agent.check.
func (g *Gateway) GenerateJSON(ctx context.Context, workspace, owner, system, prompt string) ([]byte, error) {
	config, session, err := g.Start(ctx, workspace, GenerateCapability)
	if err != nil {
		return nil, err
	}
	return g.call(ctx, owner, config, session, system, prompt, nil)
}
