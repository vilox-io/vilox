package main

import (
	"context"

	"dev.vilox/engine/internal/netplane/bilibili"
)

func resolveEnvironment(ctx context.Context, data []byte) (any, error) {
	var input bilibili.EnvironmentResolveInput
	if err := parse(data, &input); err != nil {
		return nil, err
	}
	plan, err := bilibili.ResolveEnvironment(ctx, bilibili.RemoteClient{Config: input.RemoteConfig}, input)
	if err != nil {
		return nil, err
	}
	return map[string]any{"networkEnvironment": plan.NetworkEnvironment}, nil
}
