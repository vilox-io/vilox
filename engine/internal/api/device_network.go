package api

import "context"

// EnsureRunNetwork is retained only for the execution adapter during the
// transition to the per-device capture API. It returns the proxy address, not
// a capture session.
func (s *Server) EnsureRunNetwork(ctx context.Context, workspace, deviceID, _ string) (string, error) {
	if err := s.Net.SetWorkspace(ctx, workspace); err != nil {
		return "", err
	}
	device, err := s.Authority.Device(ctx, deviceID)
	if err != nil {
		return "", err
	}
	return s.Net.EnsureDevice(ctx, device)
}
