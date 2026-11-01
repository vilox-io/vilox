package main

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func waitActualDebugCheckpoint(t *testing.T, h *blackBoxHost, workspace, runID string) contracts.DebugCheckpoint {
	t.Helper()
	deadline := time.NewTimer(12 * time.Second)
	defer deadline.Stop()
	for {
		wake := h.db.Wake()
		status := rpcValue[contracts.DebugStatus](t, h.cli, "debug.status", workspace, map[string]any{"runId": runID})
		for _, checkpoint := range status.Checkpoints {
			if checkpoint.Status == "paused" {
				return checkpoint
			}
		}
		select {
		case <-wake:
		case <-deadline.C:
			t.Fatal("actual Worker did not pause")
			return contracts.DebugCheckpoint{}
		}
	}
}
func debugToolResult(t *testing.T, h *blackBoxHost, workspace, method string, params map[string]any) (map[string]any, string) {
	t.Helper()
	script := mcpTool(1, "workspace.select", map[string]any{"workspaceId": workspace}) + mcpTool(2, method, map[string]any{"params": params})
	replies, _, transcript := mcpReplies(t, script, "", func() (*client.Client, error) { return h.mcp, nil })
	result, ok := replies[2]["result"].(map[string]any)
	if !ok {
		if rpcError := replies[2]["error"]; rpcError != nil {
			return map[string]any{"isError": true, "protocolError": rpcError}, transcript
		}
		t.Fatal("missing tool response", transcript)
	}
	return result, transcript
}
func TestMCPDebugRealWorkerResumeAndDeviceCancellation(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	workspace := h.workspace(t, "real debug protocol")
	if _, err := h.authority.Prepare(context.Background(), "fake-device-1", providers.Preparation{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
	definition := h.definition(t, workspace)
	var w contracts.Workspace
	if _, err := h.db.Get(context.Background(), "workspace", workspace, &w); err != nil {
		t.Fatal(err)
	}
	w.Policy["mcp"] = map[string]any{"view": true, "run": false}
	if err := h.db.Put(context.Background(), "workspace", workspace, workspace, w); err != nil {
		t.Fatal(err)
	}
	start := func() contracts.Run {
		return rpcValue[contracts.Run](t, h.cli, "run.start", workspace, map[string]any{"definitionHash": definition, "deviceIds": []string{"fake-device-1"}, "debug": true})
	}
	run := start()
	checkpoint := waitActualDebugCheckpoint(t, h, workspace, run.RunID)
	result, _ := debugToolResult(t, h, workspace, "debug.status", map[string]any{"runId": run.RunID})
	if result["isError"] == true {
		t.Fatal(result)
	}
	result, _ = debugToolResult(t, h, workspace, "debug.resume", map[string]any{"runId": run.RunID, "attemptId": checkpoint.AttemptID, "checkpointId": checkpoint.CheckpointID, "mode": "continue"})
	if result["isError"] != true {
		t.Fatal("view scope resumed a paused SDK operation", result)
	}
	w.Policy["mcp"].(map[string]any)["run"] = true
	if err := h.db.Put(context.Background(), "workspace", workspace, workspace, w); err != nil {
		t.Fatal(err)
	}
	result, transcript := debugToolResult(t, h, workspace, "debug.resume", map[string]any{"runId": run.RunID, "attemptId": checkpoint.AttemptID, "checkpointId": checkpoint.CheckpointID, "mode": "continue"})
	if result["isError"] == true {
		t.Fatal(transcript)
	}
	if finished := h.waitRun(t, workspace, run.RunID); finished.Verdict.ExitCode != 0 {
		raw, _ := json.Marshal(finished)
		t.Fatal(string(raw))
	}
	run = start()
	checkpoint = waitActualDebugCheckpoint(t, h, workspace, run.RunID)
	rpcValue[contracts.Run](t, h.cli, "run.cancelDevice", workspace, map[string]any{"runId": run.RunID, "deviceId": "fake-device-1"})
	result, _ = debugToolResult(t, h, workspace, "debug.resume", map[string]any{"runId": run.RunID, "attemptId": checkpoint.AttemptID, "checkpointId": checkpoint.CheckpointID, "mode": "continue"})
	if result["isError"] != true {
		t.Fatal("cancelled Worker was resumed", result)
	}
	finished := h.waitRun(t, workspace, run.RunID)
	if !slices.Contains(finished.Verdict.Flags, "cancelled") {
		t.Fatal(finished)
	}
	report := rpcValue[contracts.RunReport](t, h.cli, "report.get", workspace, map[string]any{"runId": run.RunID})
	if len(report.NativeInputs) != 0 {
		t.Fatal("cancelled gate dispatched a body input", report.NativeInputs)
	}
	for _, resource := range finished.Cleanup {
		if (resource.Critical || resource.RequiredForVerdict) && resource.Status != "closed" {
			trace := map[string]any{"run": finished, "report": report, "checkpoint": checkpoint}
			holds := []contracts.Hold{}
			for _, attempt := range report.Attempts {
				var hold contracts.Hold
				if _, err := h.db.Get(context.Background(), "hold", attempt.HoldID, &hold); err == nil {
					holds = append(holds, hold)
				}
			}
			trace["holds"] = holds
			var device contracts.Device
			_, _ = h.db.Get(context.Background(), "device", "fake-device-1", &device)
			trace["device"] = device
			file, err := os.CreateTemp("/tmp", "vilox-v2-debug-cancel-trace-*.json")
			if err != nil {
				t.Fatal(err)
			}
			body, err := json.MarshalIndent(trace, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = file.Write(body); err != nil {
				t.Fatal(err)
			}
			if err = file.Close(); err != nil {
				t.Fatal(err)
			}
			t.Fatal("cancelled debug gate left critical cleanup unresolved; trace:", file.Name())
		}
	}
}
