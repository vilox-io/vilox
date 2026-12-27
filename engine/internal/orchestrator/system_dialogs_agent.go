package orchestrator

import (
	"context"
	"log/slog"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
)

// ObserveAgentFrame can settle a declared dialog only on the live frame that
// Authority supplied under this operation's lease. The caller still consumes
// the original frame and classifies a system foreground even in manual mode.
func (o *Orchestrator) ObserveAgentFrame(ctx context.Context, workspaceID, deviceID string, projection contracts.ObservationProjection, readOnly bool) (authority.Observation, bool, error) {
	var action authority.LiveFrameAction
	systemForeground := false
	if !readOnly {
		action = func(device contracts.Device, provider providers.Provider, frame providers.RawObservation) {
			systemForeground = systemDialogPackage(device.Platform, frame.AppContext)
			if projection != contracts.ObserveTree || !systemForeground || len(frame.Tree) == 0 {
				return
			}
			workspace, err := o.Workspace(ctx, workspaceID)
			if err != nil {
				slog.WarnContext(ctx, "agent system dialog settle failed", "error", err)
				return
			}
			if !systemDialogsAccepted(workspace) {
				return
			}
			observation := contracts.Observation{AppContext: frame.AppContext, Tree: frame.Tree}
			answerDeclaredDialogsInFrame(ctx, provider, device, observation, nil,
				"workspaceId", workspaceID, "deviceId", device.DeviceID, "lane", "agent")
		}
	}
	observation, err := o.Authority.ObserveProjection(ctx, deviceID, projection, action)
	return observation, systemForeground, err
}
