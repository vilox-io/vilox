package netplane

import "context"

// RunCaptureConfigured checks optional workspace defaults. The batch owns
// its frozen scene, which can differ from the active manual capture scene.
func (n *Netplane) RunCaptureConfigured(ctx context.Context, workspace string, inheritWorkspace bool) (bool, error) {
	if n == nil || n.capture == nil || workspace == "" {
		return false, nil
	}
	state, err := n.captureWorkspaceState(ctx, workspace)
	if err != nil || !inheritWorkspace {
		return false, err
	}
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	if len(state.hosts) != 0 {
		return true, nil
	}
	environment := state.environment
	return environment != nil &&
		(len(environment.hosts) != 0 || len(environment.headers) != 0 || len(environment.upstreamCAs) != 0), nil
}
