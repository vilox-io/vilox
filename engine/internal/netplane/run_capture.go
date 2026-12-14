package netplane

import (
	"context"
)

// RunCaptureConfigured reports whether this workspace's durable network
// configuration requires capture for a run. It is read-only for the device
// and proxy plane: loading the workspace capture cache compiles the current
// scene and environment exactly as capture startup does, but it never opens
// a listener, writes device proxy state, or touches the Mac system proxy.
//
// Empty captureHosts does not enable capture by itself; likewise an empty
// network environment object only clears inherited settings and is not a
// capture requirement. Enabled scene rules are capture requirements because
// their selected responses must intercept matching traffic.
func (n *Netplane) RunCaptureConfigured(ctx context.Context, workspace string, inheritWorkspace bool) (bool, error) {
	if n == nil || n.capture == nil || workspace == "" {
		return false, nil
	}
	state, err := n.workspaceSceneState(ctx, workspace)
	if err != nil {
		return false, err
	}
	n.capture.mu.Lock()
	defer n.capture.mu.Unlock()
	if len(state.sceneRules) != 0 {
		return true, nil
	}
	if !inheritWorkspace {
		return false, nil
	}
	if len(state.hosts) != 0 {
		return true, nil
	}
	environment := state.environment
	return environment != nil &&
		(len(environment.hosts) != 0 || len(environment.headers) != 0 || len(environment.upstreamCAs) != 0), nil
}
