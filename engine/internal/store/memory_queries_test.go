package store

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func testInput(id, owner, device, session, operation, settlement string, payload any) contracts.NativeInput {
	return contracts.NativeInput{
		InputID: id, OwnerID: owner, DeviceID: device, SessionID: session,
		Operation: operation, Settlement: settlement, Payload: payload,
	}
}

func TestInputStateFromMemory(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const workspace, owner, device = "workspace_input_state", "run_input_state", "device_input_state"

	first := testInput("input_state_first", owner, device, "session", "tap", "settled", nil)
	second := testInput("input_state_second", owner, device, "session", "tap", "settled", nil)
	if err := db.Batch(ctx, []Doc{
		{Kind: "input", ID: first.InputID, Workspace: workspace, Value: first},
		{Kind: "input", ID: second.InputID, Workspace: workspace, Value: second},
	}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	state, err := db.InputState(ctx, owner, device)
	if err != nil {
		t.Fatal(err)
	}
	if state.Revision != 4 || state.Pending || state.AfterInput != second.InputID {
		t.Fatalf("initial state = %#v, want revision 4, not pending, latest %q", state, second.InputID)
	}

	running := second
	running.Settlement = "running"
	revision := int64(1)
	if err := db.Batch(ctx, []Doc{{
		Kind: "input", ID: running.InputID, Workspace: workspace, Value: running, Expected: &revision,
	}}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	state, err = db.InputState(ctx, owner, device)
	if err != nil {
		t.Fatal(err)
	}
	if state.Revision != 5 || !state.Pending || state.AfterInput != second.InputID {
		t.Fatalf("updated state = %#v, want revision 5, pending, latest %q", state, second.InputID)
	}

	if other, err := db.InputState(ctx, "run_other", device); err != nil || other != (InputState{}) {
		t.Fatalf("foreign owner state = %#v, err = %v", other, err)
	}
	if _, err := db.InputState(ctx, "", device); err == nil {
		t.Fatal("empty owner scope succeeded")
	}
}

func TestSessionInputsFromMemory(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const workspace, device, session = "workspace_session", "device_session", "session_one"

	first := testInput("input_session_first", "run_session", device, session, "tap", "settled", nil)
	second := testInput("input_session_second", "run_session", device, session, "tap", "settled", nil)
	otherSession := testInput("input_other_session", "run_session", device, "session_two", "tap", "settled", nil)
	otherWorkspace := testInput("input_other_workspace", "run_session", device, session, "tap", "settled", nil)
	if err := db.Batch(ctx, []Doc{
		{Kind: "input", ID: first.InputID, Workspace: workspace, Value: first},
		{Kind: "input", ID: second.InputID, Workspace: workspace, Value: second},
		{Kind: "input", ID: otherSession.InputID, Workspace: workspace, Value: otherSession},
		{Kind: "input", ID: otherWorkspace.InputID, Workspace: "workspace_other", Value: otherWorkspace},
	}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	bodies, err := db.SessionInputs(ctx, workspace, device, session)
	if err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 {
		t.Fatalf("session inputs = %d, want 2", len(bodies))
	}
	var ids []string
	for _, body := range bodies {
		var input contracts.NativeInput
		if err := contracts.DecodeJSON(body, &input); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, input.InputID)
	}
	if ids[0] != first.InputID || ids[1] != second.InputID {
		t.Fatalf("session input order = %v", ids)
	}
}

func TestAppInstallHistoryMergesMemoryInputs(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const device = "device_app_history"

	install := testInput("input_install_receipt", "owner", device, "session", "install", "settled", nil)
	reinstall := testInput("input_reinstall_receipt", "owner", device, "session", "reset", "settled", map[string]any{"mode": "reinstall"})
	otherReset := testInput("input_reset_other", "owner", device, "session", "reset", "settled", map[string]any{"mode": "clear"})
	otherDevice := testInput("input_other_device", "owner", "device_other", "session", "install", "settled", nil)
	if err := db.Batch(ctx, []Doc{
		{Kind: "input", ID: install.InputID, Workspace: "workspace_app", Value: install},
		{Kind: "input", ID: reinstall.InputID, Workspace: "workspace_app_other", Value: reinstall},
		{Kind: "input", ID: otherReset.InputID, Workspace: "workspace_app", Value: otherReset},
		{Kind: "input", ID: otherDevice.InputID, Workspace: "workspace_app", Value: otherDevice},
		{Kind: "app_operation", ID: "app_operation_install", Workspace: "workspace_app", Value: map[string]any{"action": "install", "deviceId": device}},
		{Kind: "app_operation", ID: "app_operation_uninstall", Workspace: "workspace_app", Value: map[string]any{"action": "uninstall", "deviceId": device}},
		{Kind: "app_operation", ID: "app_operation_other", Workspace: "workspace_app", Value: map[string]any{"action": "install", "deviceId": "device_other"}},
	}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	history, err := db.AppInstallHistory(ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]AppInstallHistoryRow{}
	for _, row := range history {
		if row.CreatedAt == "" || row.Workspace == "" || len(row.Body) == 0 {
			t.Fatalf("incomplete row %#v", row)
		}
		got[row.ID] = row
	}
	if len(got) != 4 {
		t.Fatalf("history = %#v, want 4 matching receipts", got)
	}
	if _, ok := got[otherReset.InputID]; ok {
		t.Fatal("non-reinstall reset included")
	}
	if _, ok := got[otherDevice.InputID]; ok {
		t.Fatal("other device input included")
	}
	if got[install.InputID].Kind != "input" || got[reinstall.InputID].Kind != "input" {
		t.Fatalf("native receipt kinds = %q, %q", got[install.InputID].Kind, got[reinstall.InputID].Kind)
	}
	if got["app_operation_install"].Kind != "app_operation" || got["app_operation_uninstall"].Kind != "app_operation" {
		t.Fatalf("management receipt kinds = %q, %q", got["app_operation_install"].Kind, got["app_operation_uninstall"].Kind)
	}
}

func TestLiveObservationEvidenceRefsFromMemoryHold(t *testing.T) {
	ctx := context.Background()
	db := openClosureTestStore(t)
	const workspace, device = "workspace_observation", "device_observation"

	live := contracts.Hold{HoldID: "hold_live", DeviceID: device, WorkspaceID: workspace, OwnerKind: "manual", State: "active"}
	released := contracts.Hold{HoldID: "hold_released", DeviceID: device, WorkspaceID: workspace, OwnerKind: "manual", State: "released"}
	liveObservation := map[string]any{
		"obsId": "observation_live", "origin": map[string]any{"holdId": live.HoldID},
		"deviceId": device, "treeRef": "evidence_tree", "screenshotRef": "evidence_screenshot",
	}
	releasedObservation := map[string]any{
		"obsId": "observation_released", "origin": map[string]any{"holdId": released.HoldID},
		"deviceId": device, "treeRef": "evidence_released_tree", "screenshotRef": "evidence_released_screenshot",
	}
	if err := db.Batch(ctx, []Doc{
		{Kind: "hold", ID: live.HoldID, Workspace: workspace, Value: live},
		{Kind: "hold", ID: released.HoldID, Workspace: workspace, Value: released},
		{Kind: "observation", ID: "observation_live", Workspace: workspace, Value: liveObservation},
		{Kind: "observation", ID: "observation_released", Workspace: workspace, Value: releasedObservation},
	}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	refs, err := db.LiveObservationEvidenceRefs(ctx, workspace)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || refs[0] != "evidence_tree" || refs[1] != "evidence_screenshot" {
		t.Fatalf("live observation refs = %q", refs)
	}
}
