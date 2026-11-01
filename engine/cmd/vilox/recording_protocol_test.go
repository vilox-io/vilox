package main

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func TestMCPRecordingOwnedSessionOriginalInputAndSavedTypeScript(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	workspace := h.workspace(t, "stdio recording")
	var w contracts.Workspace
	if _, err := h.db.Get(context.Background(), "workspace", workspace, &w); err != nil {
		t.Fatal(err)
	}
	w.Policy["mcp"] = map[string]any{"view": true, "device": true}
	if err := h.db.Put(context.Background(), "workspace", workspace, workspace, w); err != nil {
		t.Fatal(err)
	}
	if _, err := h.authority.Prepare(context.Background(), "fake-device-1", providers.Preparation{WorkspaceID: workspace}); err != nil {
		t.Fatal(err)
	}
	input, writer := io.Pipe()
	reader, output := io.Pipe()
	done := make(chan int, 1)
	go func() {
		done <- serveMCP(input, output, func() (*client.Client, error) { return h.mcp, nil }, "")
		output.Close()
	}()
	t.Cleanup(func() {
		writer.Close()
		reader.Close()
		select {
		case code := <-done:
			if code != 0 {
				t.Error(code)
			}
		case <-time.After(5 * time.Second):
			t.Error("recording stdio did not close")
		}
	})
	decoder := json.NewDecoder(reader)
	id := 0
	call := func(method string, params map[string]any, target any) {
		t.Helper()
		id++
		args := map[string]any{"params": params}
		if method == "workspace.select" {
			args = params
		}
		if _, err := io.WriteString(writer, mcpTool(id, method, args)); err != nil {
			t.Fatal(err)
		}
		var response struct {
			Error  any `json:"error"`
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := decoder.Decode(&response); err != nil {
			t.Fatal(err)
		}
		if response.Error != nil || response.Result.IsError || len(response.Result.Content) != 1 {
			t.Fatal(method, response)
		}
		if target != nil {
			if err := json.Unmarshal([]byte(response.Result.Content[0].Text), target); err != nil {
				t.Fatal(err)
			}
		}
		if method == "workspace.select" {
			for range 2 {
				var notification map[string]any
				if err := decoder.Decode(&notification); err != nil || notification["method"] == nil {
					t.Fatal(notification, err)
				}
			}
		}
	}
	call("workspace.select", map[string]any{"workspaceId": workspace}, nil)
	var hold contracts.Hold
	call("manual.open", map[string]any{"deviceId": "fake-device-1"}, &hold)
	var recording contracts.RecordingSession
	call("recording.start", map[string]any{"holdId": hold.HoldID, "title": "实际录制"}, &recording)
	foreign, _ := debugToolResult(t, h, workspace, "recording.status", map[string]any{"recordingId": recording.RecordingID})
	if foreign["isError"] != true {
		t.Fatal("another principal read recording", foreign)
	}
	params := map[string]any{"recordingId": recording.RecordingID, "operationId": "recorded-original-launch", "operation": "launch", "params": map[string]any{}}
	var first, repeated contracts.RecordingInputResult
	call("recording.input", params, &first)
	call("recording.input", params, &repeated)
	if first.Input.InputID == "" || first.Input.InputID != repeated.Input.InputID || len(repeated.Recording.Steps) != 1 {
		t.Fatal("repeated operation was dispatched twice", first, repeated)
	}
	var screen map[string]any
	call("manual.observe", map[string]any{"holdId": hold.HoldID}, &screen)
	if screen["markedTree"] == nil || screen["tree"] != nil || screen["screenshotRef"] == nil || screen["treeRef"] == nil {
		t.Fatal("screen lost compact tree or formal evidence", screen)
	}
	var asserted contracts.RecordingInputResult
	call("recording.input", map[string]any{"recordingId": recording.RecordingID, "operationId": "recorded-visible-greeting", "operation": "assert", "observationId": screen["obsId"], "params": map[string]any{"selector": map[string]any{"id": "greeting"}, "condition": "text", "expected": "你好，林同学"}}, &asserted)
	call("recording.stop", map[string]any{"recordingId": recording.RecordingID}, &recording)
	if recording.State != "stopped" || recording.Draft.CaseID == "" || !strings.Contains(recording.Source, ".toHaveText(") || len(recording.Steps) != 2 {
		t.Fatal(recording)
	}
	call("manual.close", map[string]any{"holdId": hold.HoldID}, nil)
}
