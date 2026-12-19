package orchestrator

import (
	"context"
	"errors"
	"log/slog"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// DialogSettle reports what the shared declared-dialog pass found and did on
// one agent-lane frame. SystemForeground means the frame owner is one of the
// platform's declared system packages — the fact a caller needs for error
// classification even when nothing was or could be answered. Answered means
// a tap landed on a declared dialog's continuing button: the frame is now
// invalid and the caller must read again rather than consume it.
type DialogSettle struct {
	Platform         string
	SystemForeground bool
	Answered         bool
	Dialog           string
}

// AnswerAgentDialogs applies the workspace's declared system-dialog policy to
// one agent-session frame. It is the same declaration and the same answering
// channel capture runs consume — detection double-anchors on the dialog's
// body copy and its continuing button, and the tap goes through the
// platform's own channel — because a system interruption is an environment
// fact, not session-specific logic. The agent lane answers only while the
// foreground owner is a declared system package; any other foreground is the
// caller's own classification problem. No provider executor fallback is
// wired here: the platform whose dialogs are declared today answers through
// its shell channel, and future entries must bring a channel of their own
// before this lane can answer them.
func (o *Orchestrator) AnswerAgentDialogs(ctx context.Context, workspaceID string, device contracts.Device,
	frameApp string, tree []contracts.UINode) (DialogSettle, error) {
	if workspaceID == "" || device.DeviceID == "" {
		return DialogSettle{}, errors.New("DIALOG_SETTLE_INPUT_INVALID")
	}
	result := DialogSettle{
		Platform:         device.Platform,
		SystemForeground: systemDialogPackage(device.Platform, frameApp),
	}
	if !result.SystemForeground || len(tree) == 0 {
		return result, nil
	}
	workspace, err := o.Workspace(ctx, workspaceID)
	if err != nil {
		return result, err
	}
	if !systemDialogsAccepted(workspace) {
		return result, nil
	}
	provider := o.Providers[device.Platform]
	if provider == nil {
		return result, nil
	}
	frame := contracts.Observation{AppContext: frameApp, Tree: tree}
	for _, dialog := range providers.SystemDialogs(device.Platform) {
		if dialogButtonBounds(frame, dialog) != nil {
			result.Dialog = dialog.ButtonID
			break
		}
	}
	if answerDeclaredDialogsInFrame(ctx, provider, device, frame, nil,
		"workspaceId", workspaceID, "deviceId", device.DeviceID, "lane", "agent") {
		result.Answered = true
	} else if result.Dialog != "" {
		slog.WarnContext(ctx, "agent system dialog answer did not land",
			"workspaceId", workspaceID, "deviceId", device.DeviceID, "button", result.Dialog)
	}
	return result, nil
}
