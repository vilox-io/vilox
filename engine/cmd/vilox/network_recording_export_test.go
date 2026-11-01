package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
)

func TestMCPNetworkRecordingExportCompleteIncompleteAndWorkspaceScope(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	workspace := h.workspace(t, "network archive export")
	ctx := context.Background()
	var w contracts.Workspace
	if _, err := h.db.Get(ctx, "workspace", workspace, &w); err != nil {
		t.Fatal(err)
	}
	w.Policy["mcp"] = map[string]any{"view": true}
	if err := h.db.Put(ctx, "workspace", workspace, workspace, w); err != nil {
		t.Fatal(err)
	}
	store, err := evidence.New(h.db)
	if err != nil {
		t.Fatal(err)
	}
	original := []byte("{\n \"version\":1,\n \"entries\":[]\n}\n")
	item, err := store.Put(ctx, workspace, "network_replay_archive", original)
	if err != nil {
		t.Fatal(err)
	}
	recording := contracts.NetworkRecording{RecordingID: "complete", BindingID: "original-binding", AttemptID: "original-attempt", State: "complete", ArchiveEvidenceID: item.EvidenceID, ArchiveHash: item.Hash, EvidenceRefs: []string{item.EvidenceID}, StartedAt: "2026-10-31T00:00:00Z"}
	if err := h.db.Put(ctx, "network_recording", recording.RecordingID, workspace, recording); err != nil {
		t.Fatal(err)
	}
	result, transcript := debugToolResult(t, h, workspace, "network.recording.export", map[string]any{"recordingId": recording.RecordingID})
	if result["isError"] == true {
		t.Fatal(transcript)
	}
	text := result["content"].([]any)[0].(map[string]any)["text"].(string)
	destination := filepath.Join(t.TempDir(), "replay.json")
	saved, err := writeNetworkRecordingExport(json.RawMessage(text), workspace, destination)
	if err != nil || saved.Hash != item.Hash {
		t.Fatal(saved, err)
	}
	actual, err := os.ReadFile(destination)
	if err != nil || string(actual) != string(original) {
		t.Fatal("archive was re-encoded", string(actual), err)
	}
	if _, err := writeNetworkRecordingExport(json.RawMessage(text), workspace, destination); err == nil {
		t.Fatal("overwrote replay asset")
	}
	recording.RecordingID = "incomplete"
	recording.State = "recording"
	if err := h.db.Put(ctx, "network_recording", recording.RecordingID, workspace, recording); err != nil {
		t.Fatal(err)
	}
	recording.RecordingID = "foreign"
	recording.State = "complete"
	if err := h.db.Put(ctx, "network_recording", recording.RecordingID, "other-workspace", recording); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"incomplete", "foreign"} {
		result, transcript := debugToolResult(t, h, workspace, "network.recording.export", map[string]any{"recordingId": id})
		if result["isError"] != true {
			t.Fatal(id, transcript)
		}
	}
}
func TestNetworkRecordingExportRejectsCorruptTruncatedOrForeignPayloadBeforeWriting(t *testing.T) {
	original := []byte(`{"version":1,"entries":[]}`)
	sum := sha256.Sum256(original)
	payload := contracts.EvidencePayload{Item: contracts.EvidenceItem{EvidenceID: "archive", WorkspaceID: "w", Kind: "network_replay_archive", Hash: hex.EncodeToString(sum[:]), Size: "26"}, Base64: base64.StdEncoding.EncodeToString(original)}
	for _, kind := range []string{"hash", "truncated", "workspace", "base64", "size"} {
		t.Run(kind, func(t *testing.T) {
			bad := payload
			switch kind {
			case "hash":
				bad.Item.Hash = "changed"
			case "truncated":
				bad.Item.Truncated = true
			case "workspace":
				bad.Item.WorkspaceID = "foreign"
			case "base64":
				bad.Base64 = "bad!"
			case "size":
				bad.Item.Size = "1"
			}
			raw, _ := json.Marshal(bad)
			path := filepath.Join(t.TempDir(), "must-not-exist")
			if _, err := writeNetworkRecordingExport(raw, "w", path); err == nil {
				t.Fatal("corrupt payload written")
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
	}
}
