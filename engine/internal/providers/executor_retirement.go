package providers

import "context"

// ExecutorResourceRetirementContext binds resource cleanup to the already accepted
// platform transaction that proved an executor package absent.
type ExecutorResourceRetirementContext struct {
	ReplacementID string
	Proof         string
}

type executorResourceRetirementContextKey struct{}

func WithExecutorResourceRetirement(ctx context.Context, replacementID, proof string) context.Context {
	if replacementID == "" || proof == "" {
		return ctx
	}
	return context.WithValue(ctx, executorResourceRetirementContextKey{}, ExecutorResourceRetirementContext{
		ReplacementID: replacementID,
		Proof:         proof,
	})
}

func ExecutorResourceRetirement(ctx context.Context) (ExecutorResourceRetirementContext, bool) {
	value, ok := ctx.Value(executorResourceRetirementContextKey{}).(ExecutorResourceRetirementContext)
	return value, ok && value.ReplacementID != "" && value.Proof != ""
}
