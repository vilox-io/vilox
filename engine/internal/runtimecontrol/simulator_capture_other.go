//go:build !darwin

package runtimecontrol

import "context"

func (p Paths) installSimulatorCapture(ctx context.Context, base, installationID string) error {
	return nil
}
