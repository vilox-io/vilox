package model

import "context"

type inferenceDisabled struct{}

// Qualification uses the normal attempt path with inference explicitly
// forbidden. This is an execution mode, never a quota or billing policy.
func WithoutInference(ctx context.Context) context.Context {
	return context.WithValue(ctx, inferenceDisabled{}, true)
}
