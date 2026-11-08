//go:build !darwin

package runtimecontrol

import "context"

func preserveSigningIdentity(ctx context.Context, candidates []string, previous ...string) error {
	return nil
}
