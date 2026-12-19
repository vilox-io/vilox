package agentloop

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/model"
)

func (s *Service) preserveObservation(ctx context.Context, workspace, method string, result any) (any, []EvidenceRef, error) {
	object, ok := result.(map[string]any)
	if s.Evidence == nil || !ok || (method != "device.observe" && method != "web.observe") {
		return result, nil, nil
	}
	refs := []EvidenceRef{}
	if method == "web.observe" {
		return s.preserveWebSnapshot(ctx, workspace, object, refs)
	}
	save := func(kind string, body []byte) error {
		item, err := s.Evidence.PutDurable(ctx, workspace, kind, body)
		if err != nil {
			return err
		}
		refs = append(refs, EvidenceRef{Kind: kind, Ref: item.EvidenceID})
		object[kind] = map[string]any{"evidenceId": item.EvidenceID, "bytes": len(body)}
		return nil
	}
	if encoded, ok := object["screenshot"].(string); ok && encoded != "" {
		body, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(body) == 0 {
			return nil, nil, errors.New("AGENT_SCREENSHOT_INVALID")
		}
		if err := save("screenshot", body); err != nil {
			return nil, nil, err
		}
	}
	if tree := object["tree"]; tree != nil {
		body, err := json.Marshal(tree)
		if err != nil {
			return nil, refs, err
		}
		if err := save("tree", body); err != nil {
			return nil, refs, err
		}
	}
	return object, refs, nil
}

// preserveWebSnapshot archives the DOM snapshot web.inspect captured into the
// transient lane. The raw capture carries form values and raw URLs, so it can
// never be copied verbatim: the durable record is the de-valued projection
// built here from one read of the transient bytes. Once the archive exists,
// the transient original is destroyed; nothing in the engine reads it again.
func (s *Service) preserveWebSnapshot(ctx context.Context, workspace string, object map[string]any, refs []EvidenceRef) (any, []EvidenceRef, error) {
	id, ok := object["evidenceId"].(string)
	if !ok || id == "" {
		return object, refs, nil
	}
	body, _, err := s.Evidence.ReadOwned(ctx, id, workspace)
	if err != nil {
		return nil, nil, err
	}
	var capture contracts.WebInspection
	if err := json.Unmarshal(body, &capture); err != nil {
		s.Evidence.Delete(id)
		return nil, nil, errors.New("EVIDENCE_ARCHIVE_INVALID")
	}
	archived, err := json.Marshal(archiveWebInspection(capture))
	if err != nil {
		return nil, nil, errors.New("EVIDENCE_ARCHIVE_INVALID")
	}
	stored, err := s.Evidence.PutDurable(ctx, workspace, "dom_snapshot", archived)
	if err != nil {
		return nil, nil, err
	}
	object["evidenceId"] = stored.EvidenceID
	refs = append(refs, EvidenceRef{Kind: "evidence", Ref: stored.EvidenceID})
	// The session record now references only the de-valued durable copy, so
	// the raw transient capture must not survive the archival point. Only the
	// exact id this observe read is destroyed; durable rows and other owners'
	// transient items are never touched. A repeated observe of an unchanged
	// page dedupes into the same durable row, in which case the ids coincide
	// and the row is durable, so deletion stays a no-op by construction.
	if stored.EvidenceID != id {
		s.Evidence.Delete(id)
	}
	return object, refs, nil
}

func (s *Service) describeObservation(ctx context.Context, session Session, result any, refs []EvidenceRef, question string) error {
	if session.Screen == nil {
		return errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
	}
	if session.Screen.Protected || session.Screen.ValuesRedacted {
		return errors.New("AGENT_PROTECTED_SCREEN")
	}
	object, ok := result.(map[string]any)
	if !ok {
		return errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
	}
	for _, ref := range refs {
		if ref.Kind != "screenshot" {
			continue
		}
		raw, err := s.DescribeScreen(ctx, session.WorkspaceID, session.ID, ref.Ref, question)
		if err != nil {
			return err
		}
		grounding, err := model.ParseScreenGrounding(raw, ref.Ref)
		if err != nil {
			return err
		}
		object["description"] = grounding.Description
		structured := map[string]any{"evidenceRef": grounding.EvidenceRef}
		if len(grounding.Regions) > 0 {
			structured["regions"] = grounding.Regions
		}
		object["grounding"] = structured
		return nil
	}
	return errors.New("SCREENSHOT_UNAVAILABLE")
}

// Wait on a change in the projected screen. Animation pixels and capture
// timestamps cannot advance a decision. No input is issued by this wait.
func (s *Service) waitForScreenChange(ctx context.Context, session Session) (Session, error) {
	return s.executeTool(ctx, session, "device.observe", map[string]any{
		"tree": true, "deviceId": session.Screen.DeviceID, "waitForChange": true,
	})
}

// A navigation animation can expose both page trees with the same named
// controls but different text. A second identical projection is a genuine
// repeated control, so keep it for normal scoped selector resolution.
func conflictingLabels(screen *liveScreen) bool {
	if screen == nil {
		return false
	}
	seen := make(map[string]string)
	for _, node := range screen.Nodes {
		if node.ID == "" || node.Text == "" {
			continue
		}
		if text, ok := seen[node.ID]; ok && text != node.Text {
			return true
		}
		seen[node.ID] = node.Text
	}
	return false
}

// The compact node list is only one part of the live decision state. A
// boundary or privacy class can change beyond the 120-node projection while
// the projected nodes remain byte-for-byte equal.
func sameObservedScreen(current, previous *liveScreen) bool {
	if current == nil || previous == nil {
		return false
	}
	return current.Truncated == previous.Truncated &&
		current.WebViewBoundary == previous.WebViewBoundary &&
		current.Protected == previous.Protected &&
		current.ValuesRedacted == previous.ValuesRedacted &&
		reflect.DeepEqual(current.Nodes, previous.Nodes)
}

type liveObservationKey struct{}

func requireLiveObservation(ctx context.Context) context.Context {
	return context.WithValue(ctx, liveObservationKey{}, true)
}

func liveObservationRequired(ctx context.Context) bool {
	required, _ := ctx.Value(liveObservationKey{}).(bool)
	return required
}

func (s *Service) callTool(ctx context.Context, session Session, method string, params map[string]any) (any, error) {
	if method == "device.act" {
		if err := expandRepeatedInput(params); err != nil {
			return nil, err
		}
	}
	wait := method == "device.observe" && params["waitForChange"] == true && session.Screen != nil
	var afterAction bool
	var launchedApp string
	if n := len(session.Calls); method == "device.observe" && n >= 2 && session.Calls[n-1].Status == "running" {
		previous := session.Calls[n-2]
		if previous.Status == "done" {
			afterAction = previous.Method == "device.act"
			if previous.Method == "app.launch" {
				launchedApp = stringValue(decode(previous.Params)["appId"])
			}
		}
	}
	targetApp := ""
	if method == "device.observe" {
		targetApp = stringValue(session.Target.App)
	}
	if wait || afterAction || launchedApp != "" || targetApp != "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	var transition *liveScreen
	appMismatch := false
	// The last evaluated frame's foreground facts: they decide which terminal
	// verdict an exhausted budget reports and which frame is worth archiving.
	lastApp := ""
	lastSystemForeground := false
	var lastFrame map[string]any
	terminal := func() error {
		return s.foregroundFailure(ctx, session.WorkspaceID, lastApp, lastSystemForeground, lastFrame)
	}
	for {
		result, err := s.Call(ctx, session.WorkspaceID, method, params)
		if err != nil {
			// A read that the budget interrupts mid-flight carries no new
			// frame, so the verdict still belongs to the last evaluated one.
			if appMismatch && ctx.Err() == context.DeadlineExceeded {
				return nil, terminal()
			}
			return nil, err
		}
		value, err := jsonValue(result)
		if err != nil || method != "device.observe" {
			return value, err
		}
		view, _ := value.(map[string]any)
		if (session.liveDecision() || liveObservationRequired(ctx)) && (view["source"] != "live" || view["stale"] != false) {
			return nil, errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
		}
		// The foreground ownership fact stands on its own, ahead of every
		// convergence condition: no wrong-app frame may settle a wait, an
		// after-action readback or a plain observation. It is re-evaluated
		// per frame, so a target that returns to the foreground converges
		// normally no matter how long it was absent.
		appMismatch = targetApp != "" && stringValue(view["appId"]) != targetApp
		if appMismatch {
			lastApp = stringValue(view["appId"])
			lastSystemForeground, _ = view["systemForeground"].(bool)
			lastFrame = view
		}
		switch {
		case launchedApp != "":
			// Launch acceptance may precede the first foreground frame. A
			// targeted session never completes a launch of another app
			// (AGENT_APP_SWITCH_DENIED), so a launched app here is always the
			// session target and appMismatch already tracks its absence; this
			// case only decides which frame settles the readback.
			if view["appId"] == launchedApp && view["source"] == "live" && view["stale"] == false {
				return value, nil
			}
		case appMismatch:
			// The target app leaving the foreground is a legitimate
			// intermediate state: executor recovery, a system sheet or a
			// transient user switch all suspend it while it stays installed.
			// Nothing returns here: the loop keeps polling inside the budget,
			// and only a mismatch still standing when the budget ends becomes
			// the app change this verdict protects inputs against. Declared
			// system dialogs in front of the target are answered inside the
			// session's own read path, so a converging frame here is already
			// the settled screen; what still mismatches at the deadline is
			// either an undeclared system surface or a genuinely different
			// foreground, and both fail the input they were about to validate.
		case wait:
			next := compactScreen(ToolCall{Params: encode(params)}, view)
			if next == nil || next.AppID != session.Screen.AppID || !sameObservedScreen(next, session.Screen) {
				return value, nil
			}
		case afterAction:
			current := compactScreen(ToolCall{}, view)
			if !conflictingLabels(current) || transition != nil && reflect.DeepEqual(current.Nodes, transition.Nodes) {
				return value, nil
			}
			transition = current
		default:
			return value, nil
		}
		select {
		case <-ctx.Done():
			if appMismatch && ctx.Err() == context.DeadlineExceeded {
				return nil, terminal()
			}
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// foregroundFailure is the terminal verdict for a convergence budget that
// expired with the target app still out of the foreground. An undeclared
// system-owned foreground is its own failure class: the session cannot act
// there and nothing declared it answerable, so the audit must be able to tell
// it apart from the target being replaced by another application. Either way
// the last mismatched frame is archived as durable evidence — the failure
// record so far carried only a bare error code with no proof of what the
// device actually showed.
func (s *Service) foregroundFailure(ctx context.Context, workspace, foreground string, system bool, frame map[string]any) error {
	evidence := ""
	if frame != nil && s.Evidence != nil {
		if _, refs, err := s.preserveObservation(ctx, workspace, "device.observe", frame); err == nil {
			for _, ref := range refs {
				if ref.Kind == "tree" {
					evidence = ref.Ref
					break
				}
			}
			if evidence == "" && len(refs) > 0 {
				evidence = refs[0].Ref
			}
		}
	}
	detail := ""
	if foreground != "" {
		detail = fmt.Sprintf(": foreground %s", foreground)
	}
	if evidence != "" {
		detail += fmt.Sprintf(", evidence %s", evidence)
	}
	if system {
		return fmt.Errorf("AGENT_SYSTEM_DIALOG_UNHANDLED%s", detail)
	}
	return fmt.Errorf("AGENT_APP_CHANGED%s", detail)
}

// A model decision can outlive the screen it addressed. Inspect the current
// tree before dispatch, and return the new observation instead of applying
// the stale input. The device still validates the selector at action time.
func (s *Service) checkActionScreen(ctx context.Context, session Session) (any, error) {
	if session.Screen == nil {
		return nil, errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
	}
	params := map[string]any{"deviceId": session.Screen.DeviceID, "tree": true}
	result, err := s.callTool(ctx, session, "device.observe", params)
	if err != nil {
		return nil, err
	}
	view, _ := result.(map[string]any)
	current := compactScreen(ToolCall{Params: encode(params)}, view)
	if current == nil {
		return nil, errors.New("AGENT_LIVE_OBSERVATION_REQUIRED")
	}
	if current.AppID != session.Screen.AppID {
		return nil, errors.New("AGENT_APP_CHANGED")
	}
	if !sameObservedScreen(current, session.Screen) {
		return result, nil
	}
	return nil, nil
}
