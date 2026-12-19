package orchestrator

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/store"
)

func systemDialogPackage(platform, pkg string) bool {
	return slices.Contains(providers.SystemDialogApps(platform), pkg)
}

// SystemDialogOwnerCandidate reports whether a foreground owner is a declared
// system package on any platform. It is the cheap gate ahead of device
// resolution: business frames — the overwhelming majority — are rejected by
// string comparison alone, and only a genuine system surface pays the live
// device lookup the exact platform check requires.
func SystemDialogOwnerCandidate(pkg string) bool {
	for _, platform := range []string{"android", "ios", "harmony"} {
		if systemDialogPackage(platform, pkg) {
			return true
		}
	}
	return false
}

func systemDialogsAccepted(workspace contracts.Workspace) bool {
	value, ok := workspace.Policy["systemDialogs"].(string)
	return !ok || value != "manual"
}

func acceptsDeclaredDialogs(workspace contracts.Workspace, platform string) bool {
	return systemDialogsAccepted(workspace) && len(providers.SystemDialogs(platform)) > 0
}

func systemDialogApp(platform string, observation contracts.Observation) string {
	if systemDialogPackage(platform, observation.AppContext) {
		return observation.AppContext
	}
	present := map[string]bool{}
	var visit func([]contracts.UINode)
	visit = func(nodes []contracts.UINode) {
		for _, node := range nodes {
			if systemDialogPackage(platform, node.Package) && (node.Visible == nil || *node.Visible) {
				present[node.Package] = true
			}
			visit(node.Children)
		}
	}
	visit(observation.Tree)
	if len(present) == 1 {
		for pkg := range present {
			return pkg
		}
	}
	return ""
}

// A wait/read for the system window itself must not be mistaken for the
// interruption that the dialog causes for the business target.
func selectorUsesDialogPackage(selector any, pkg string) bool {
	switch value := selector.(type) {
	case map[string]any:
		for key, item := range value {
			if key == "package" {
				if name, ok := item.(string); ok && name == pkg {
					return true
				}
			}
			if selectorUsesDialogPackage(item, pkg) {
				return true
			}
		}
	case []any:
		for _, item := range value {
			if selectorUsesDialogPackage(item, pkg) {
				return true
			}
		}
	}
	return false
}

func nodeVisible(node contracts.UINode) bool {
	return node.Visible == nil || *node.Visible
}

func nodeHasID(node contracts.UINode, id string) bool {
	return node.ID == id || node.NodeID == id
}

// dialogButtonBounds locates the continuing button of one declared system
// dialog inside an observation. Both anchors must hold: the body copy carries
// the dialog's TextMarker and a visible, clickable button matches the entry's
// accessibility id — with the caption as fallback for builds that drop ids.
// Requiring the marker is what separates the WLAN warning from every other
// surface the same OS package renders, including the plain home screen.
func dialogButtonBounds(observation contracts.Observation, dialog providers.SystemDialog) []int64 {
	markerFound := false
	var button *contracts.UINode
	markers := dialog.Markers()
	captions := dialog.ButtonCaptions()
	var visit func(nodes []contracts.UINode)
	visit = func(nodes []contracts.UINode) {
		for i := range nodes {
			node := &nodes[i]
			for _, marker := range markers {
				if containsFold(node.Text, marker) {
					markerFound = true
					break
				}
			}
			if node.Clickable && nodeVisible(*node) {
				captionHit := false
				for _, caption := range captions {
					if node.Text == caption {
						captionHit = true
						break
					}
				}
				if nodeHasID(*node, dialog.ButtonID) || captionHit {
					button = node
				}
			}
			visit(node.Children)
		}
	}
	visit(observation.Tree)
	if !markerFound || button == nil || len(button.Bounds) != 4 {
		return nil
	}
	return button.Bounds
}

func containsFold(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	return len(haystack) >= len(needle) && indexFold(haystack, needle) >= 0
}

// indexFold reports the byte offset of needle inside haystack, matching
// ASCII case-insensitively. The dialog copy Vilox anchors on is OS-rendered
// English on the builds HarmonyOS ships; a case-insensitive scan keeps the
// match stable across capitalization tweaks without pulling unicode tables
// into the hot path.
func indexFold(haystack, needle string) int {
	if len(needle) > len(haystack) {
		return -1
	}
	for start := 0; start+len(needle) <= len(haystack); start++ {
		matched := true
		for i := 0; i < len(needle); i++ {
			if lowerASCII(haystack[start+i]) != lowerASCII(needle[i]) {
				matched = false
				break
			}
		}
		if matched {
			return start
		}
	}
	return -1
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// answerDeclaredDialogsInFrame is the shared detection-and-answer pass both
// capture-run steps and agent sessions consume. It answers the OS popups the
// platform contract declares answerable, in place, before the caller re-reads
// the screen. Detection runs on an observation the caller already paid
// for, so only a dialog actually present costs a tap. The shell-channel
// provider path is authoritative where it exists — Harmony's declared popups
// are sceneboard UIExtension surfaces the executor's act path cannot settle
// (no focused window carries the overlay's bundle), so the provider drives the
// foreground tap through its shell channel. Platforms without such a channel
// fall through to executorTap, whose own admission still governs the press: a
// button that moved or vanished underneath is the executor's failure to
// report, never a blind press.
func answerDeclaredDialogsInFrame(ctx context.Context, provider providers.Provider, device contracts.Device,
	frame contracts.Observation, executorTap func(context.Context, int64, int64) error, logArgs ...any) bool {
	dismissed := false
	for _, dialog := range providers.SystemDialogs(device.Platform) {
		bounds := dialogButtonBounds(frame, dialog)
		if bounds == nil {
			continue
		}
		x := (bounds[0] + bounds[2]) / 2
		y := (bounds[1] + bounds[3]) / 2

		if answerer, ok := provider.(interface {
			DismissSystemDialog(context.Context, contracts.Device, int64, int64) (bool, error)
		}); ok {
			answered, err := answerer.DismissSystemDialog(ctx, device, x, y)
			switch {
			case err != nil:
				slog.WarnContext(ctx, "system dialog answer channel failed",
					append(append([]any{}, logArgs...), "button", dialog.ButtonID, "error", err)...)
			case answered:
				dismissed = true
				slog.InfoContext(ctx, "system dialog answered",
					append(append([]any{}, logArgs...), "button", dialog.ButtonID, "x", x, "y", y)...)
			}
			continue
		}

		if executorTap == nil {
			continue
		}
		// A dismissal failure is deliberately silent toward the caller: the
		// next observation still sees the dialog and reports it exactly as
		// it would without this pass, so nothing is masked.
		err := executorTap(ctx, x, y)
		switch {
		case err != nil:
			slog.WarnContext(ctx, "system dialog answer transport failed",
				append(append([]any{}, logArgs...), "button", dialog.ButtonID, "error", err)...)
		default:
			dismissed = true
			slog.InfoContext(ctx, "system dialog answered",
				append(append([]any{}, logArgs...), "button", dialog.ButtonID, "x", x, "y", y)...)
		}
	}
	return dismissed
}

// dismissSystemDialogs answers declared popups on a step's own frame. The
// executor fallback mirrors the device-act path exactly: the app is the live
// foreground owner of this frame, the point target is the executor's array
// form, and the timeout keeps a wedged read inside one bounded operation
// instead of hanging the step's own deadline.
func (c *cellRun) dismissSystemDialogs(ctx context.Context, observation contracts.Observation) bool {
	if !systemDialogsAccepted(c.workspace) {
		return false
	}
	return answerDeclaredDialogsInFrame(ctx, c.provider, c.device, observation, func(ctx context.Context, x, y int64) error {
		sequence, err := c.nextSequence()
		if err != nil {
			return err
		}
		params := map[string]any{
			"app":       observation.AppContext,
			"target":    map[string]any{"point": []int64{x, y}},
			"action":    map[string]any{"kind": "tap"},
			"capture":   "none",
			"timeoutMs": int64(15000),
		}
		command := contracts.NativeCommand{
			ProtocolVersion: contracts.NativeProtocolVersion,
			RequestID:       store.ID("dialog"),
			SessionID:       c.device.SessionID,
			Sequence:        sequence,
			Operation:       "act",
			Params:          params,
			TimeoutMs:       15000,
		}
		reply, err := c.provider.Execute(ctx, c.device, command)
		switch {
		case err != nil:
			return err
		case reply.Status != "completed":
			return fmt.Errorf("system dialog answer not completed: status %s code %s", reply.Status, reply.Code)
		}
		return nil
	}, "runId", c.runID)
}

// settleSystemDialog gates one observation before a step's loop consumes it:
// it answers declared OS popups once and reports whether the screen must be
// re-read. The re-read is what every consumer keys on — the dialog is gone,
// the button moved, or the answer failed — so no caller ever resolves or
// waits on a frame the dismissal just invalidated. A re-read that still
// shows the dialog falls through to the step's own policy, which for a
// business selector means the standing OBSERVATION_SYSTEM_DIALOG outcome.
func (c *cellRun) settleSystemDialog(ctx context.Context, observation contracts.Observation) bool {
	return c.dismissSystemDialogs(ctx, observation)
}

func (c *cellRun) acceptsDeclaredDialogs() bool {
	return acceptsDeclaredDialogs(c.workspace, c.device.Platform)
}

// During input, limit shell observations to capture runs. They share the
// accessibility connection with editor readback.
func (c *cellRun) watchCaptureWarning() bool {
	return c.acceptsDeclaredDialogs() && c.o.Net.DeviceProxy(c.device.DeviceID) != ""
}

type systemDialogAnswerer interface {
	AnswerDeclaredSystemDialogs(context.Context, contracts.Device, time.Time) (bool, error)
}

func answerDeclaredSystemDialogs(ctx context.Context, provider providers.Provider, device contracts.Device, onLaunch bool, logArgs ...any) {
	shell, shellCapable := provider.(systemDialogAnswerer)
	if !shellCapable {
		return
	}
	// Inspect immediately at launch. For actions use the existing scan
	// cadence so quick inputs can finish without a competing shell dump.
	for first := true; ctx.Err() == nil; first = false {
		since := time.Now()
		if !first || !onLaunch {
			select {
			case <-ctx.Done():
				return
			case <-time.After(400 * time.Millisecond):
			}
		}
		answered, err := shell.AnswerDeclaredSystemDialogs(ctx, device, since)
		switch {
		case err != nil && ctx.Err() != nil:
			return
		case err != nil:
			slog.WarnContext(ctx, "system dialog watch read failed", append([]any{"error", err}, logArgs...)...)
		case answered:
			slog.InfoContext(ctx, "system dialog watch answered a popup", logArgs...)
		}
	}
}

func (c *cellRun) answerSystemDialogsDuring(ctx context.Context, onLaunch bool) {
	answerDeclaredSystemDialogs(ctx, c.provider, c.device, onLaunch, "runId", c.runID)
}

func (o *Orchestrator) WatchLaunchDialogs(ctx context.Context, workspaceID string, device contracts.Device, provider providers.Provider) {
	if _, ok := provider.(systemDialogAnswerer); !ok {
		return
	}
	workspace, err := o.Workspace(ctx, workspaceID)
	if err != nil || !acceptsDeclaredDialogs(workspace, device.Platform) {
		return
	}
	go answerDeclaredSystemDialogs(ctx, provider, device, true, "workspaceId", workspaceID, "deviceId", device.DeviceID)
}
