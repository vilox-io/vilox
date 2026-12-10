package orchestrator

import (
	"context"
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

func systemDialogsAccepted(workspace contracts.Workspace) bool {
	value, ok := workspace.Policy["systemDialogs"].(string)
	return !ok || value != "manual"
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

// dismissSystemDialogs answers the OS popups the platform contract declares
// answerable, in place, before the caller re-reads the screen. The tap goes
// through the same provider the step uses, so the executor applies its own
// coordinate admission: a button that moved or vanished underneath us is the
// executor's failure to report, never a blind press. The observation is one
// the caller already paid for; only a dialog actually present costs a tap.
func (c *cellRun) dismissSystemDialogs(ctx context.Context, observation contracts.Observation) bool {
	if !systemDialogsAccepted(c.workspace) {
		return false
	}
	dismissed := false
	for _, dialog := range providers.SystemDialogs(c.device.Platform) {
		bounds := dialogButtonBounds(observation, dialog)
		if bounds == nil {
			continue
		}
		x := (bounds[0] + bounds[2]) / 2
		y := (bounds[1] + bounds[3]) / 2

		// The platform owns how a system overlay is answered. Harmony's
		// declared popups are sceneboard UIExtension surfaces the executor's
		// act path cannot settle (no focused window carries the overlay's
		// bundle), so the provider drives the foreground tap through its shell
		// channel. Platforms without such a channel fall through to the
		// executor, whose own admission still governs the press.
		if answerer, ok := c.provider.(interface {
			DismissSystemDialog(context.Context, contracts.Device, int64, int64) (bool, error)
		}); ok {
			answered, err := answerer.DismissSystemDialog(ctx, c.device, x, y)
			switch {
			case err != nil:
				slog.WarnContext(ctx, "system dialog answer channel failed",
					"runId", c.runID, "button", dialog.ButtonID, "error", err)
			case answered:
				dismissed = true
				slog.InfoContext(ctx, "system dialog answered",
					"runId", c.runID, "button", dialog.ButtonID, "x", x, "y", y)
			}
			continue
		}

		sequence, err := c.nextSequence()
		if err != nil {
			return dismissed
		}
		// The command mirrors the device-act path exactly: the app is the live
		// foreground owner of this frame, the point target is the executor's
		// array form, and the timeout keeps a wedged read inside one bounded
		// operation instead of hanging the step's own deadline.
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
		// A dismissal failure is deliberately silent toward the step outcome:
		// the caller's next observation still sees the dialog and reports
		// OBSERVATION_SYSTEM_DIALOG exactly as it would without this pass,
		// so nothing is masked.
		reply, err := c.provider.Execute(ctx, c.device, command)
		switch {
		case err != nil:
			slog.WarnContext(ctx, "system dialog answer transport failed",
				"runId", c.runID, "button", dialog.ButtonID, "error", err)
		case reply.Status != "completed":
			slog.WarnContext(ctx, "system dialog answer not completed",
				"runId", c.runID, "button", dialog.ButtonID, "status", reply.Status, "code", reply.Code)
		default:
			dismissed = true
			slog.InfoContext(ctx, "system dialog answered",
				"runId", c.runID, "button", dialog.ButtonID, "x", x, "y", y)
		}
	}
	return dismissed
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

// answerSystemDialogsDuring watches the foreground for the lifetime of ctx
// and answers every declared system dialog that surfaces. A native act whose
// target lives behind a mid-operation popup otherwise burns its own timeout
// resampling a screen it can never reach; this watcher is the act's only
// in-flight defense because the executor cannot drive the OS-owned overlay
// itself. Detection is keyed on the platform's own dialog contract and the
// read+dispatch channel stays inside the provider — the executor lane is
// occupied by the very act this watcher protects, so a watcher that routed
// through engine observe would queue behind the session's active slot and
// never reach the screen at all. Platforms whose provider does not expose a
// shell-driven answer channel therefore skip this watcher entirely: their
// acts keep the standing behavior, never gain a hidden dismissal the
// platform cannot actually deliver. Read failures are absorbed quietly: a
// popup we cannot see is indistinguishable from one that is not there, and
// the act's own admission still governs the dispatch.
//
// The polling cadence trades latency against cost. The WLAN offline warning
// must be answered before the executor's focused-window retry budget runs
// out — typically thousands of milliseconds — so a few hundred milliseconds
// per cycle is comfortably inside budget while keeping the actuator-neutral
// tree reads from starving the executor's own sampling. Nothing here
// dispatches input beyond the dismissal the platform contract declares.
func (c *cellRun) answerSystemDialogsDuring(ctx context.Context) {
	if !systemDialogsAccepted(c.workspace) {
		return
	}
	shell, shellCapable := c.provider.(interface {
		AnswerDeclaredSystemDialogs(context.Context, contracts.Device) (bool, error)
	})
	if !shellCapable {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		answered, err := shell.AnswerDeclaredSystemDialogs(ctx, c.device)
		if err != nil {
			slog.WarnContext(ctx, "system dialog watch read failed",
				"runId", c.runID, "error", err)
		} else if answered {
			slog.InfoContext(ctx, "system dialog watch answered a popup",
				"runId", c.runID)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(400 * time.Millisecond):
		}
	}
}
