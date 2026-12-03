package netplane

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

func TestMergeMockImportAppendsResponsesAndMergesScenes(t *testing.T) {
	ctx := context.Background()
	n, workspace := mockLibraryTestNetplane(t)
	existing := mockLibraryTestRule("existing", "existing", http.MethodGet, "api.test", "/x",
		mockLibraryTestResponse("one", http.StatusOK, `{"value":1}`))
	saved, err := n.SaveMockRule(ctx, workspace, "", existing)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Library.Rules[0].Hash == "" {
		t.Fatal("saved rule has no hash")
	}
	imported := contracts.MockLibrary{
		Rules: []contracts.MockRule{
			{
				RuleID: "hassan-rule",
				Name:   "hassan-rule",
				Match:  contracts.MockMatch{Method: http.MethodGet, Host: "api.test", Path: "/x"},
				Responses: []contracts.MockResponse{
					mockLibraryTestResponse("import-a", http.StatusOK, `{"value":2}`),
					mockLibraryTestResponse("import-b", http.StatusCreated, `{"value":3}`),
				},
			},
			{
				RuleID:    "new-rule",
				Name:      "new-rule",
				Match:     contracts.MockMatch{Method: http.MethodGet, Host: "api.test", Path: "/y"},
				Responses: []contracts.MockResponse{mockLibraryTestResponse("new-one", http.StatusOK, `{"value":4}`)},
			},
		},
		Scenes: []contracts.MockScene{{
			SceneID: "import-scene",
			Name:    "导入",
			Selections: map[string]any{
				"hassan-rule": "import-b",
				"new-rule":    "new-one",
			},
		}},
		ActiveSceneID: "import-scene",
	}
	library, sceneIDs, counts, err := n.mergeMockImport(ctx, workspace, imported)
	if err != nil {
		t.Fatal(err)
	}
	if counts.rules != 1 || counts.responses != 3 || counts.scenes != 1 {
		t.Fatalf("counts = %#v", counts)
	}
	merged := findMockRule(library.Rules, "existing")
	if merged == nil || len(merged.Responses) != 3 {
		t.Fatalf("existing rule responses = %#v", merged)
	}
	if merged.Responses[1].ResponseID != "import-a" || merged.Responses[2].ResponseID != "import-b" {
		t.Fatalf("appended responses = %#v", merged.Responses)
	}
	scene := findMockSceneByName(library.Scenes, "导入")
	if scene == nil || sceneIDs["导入"] != scene.SceneID {
		t.Fatalf("merged scene = %#v ids=%#v", scene, sceneIDs)
	}
	if scene.Selections["existing"] != "import-b" || scene.Selections["new-rule"] != "new-one" {
		t.Fatalf("scene selections = %#v", scene.Selections)
	}
	if len(library.Rules) != 2 {
		t.Fatalf("rules = %d, want 2", len(library.Rules))
	}
	again := contracts.MockLibrary{
		Rules: []contracts.MockRule{{
			RuleID:    "hassan-rule",
			Name:      "hassan-rule",
			Match:     contracts.MockMatch{Method: http.MethodGet, Host: "api.test", Path: "/x"},
			Responses: []contracts.MockResponse{mockLibraryTestResponse("import-c", http.StatusAccepted, `{"value":5}`)},
		}},
		Scenes: []contracts.MockScene{{
			SceneID:    "another-scene",
			Name:       "导入",
			Selections: map[string]any{"hassan-rule": "import-c"},
		}},
		ActiveSceneID: "another-scene",
	}
	library, _, counts, err = n.mergeMockImport(ctx, workspace, again)
	if err != nil {
		t.Fatal(err)
	}
	scene = findMockSceneByName(library.Scenes, "导入")
	if scene == nil || scene.SceneID != sceneIDs["导入"] || scene.Selections["existing"] != "import-c" {
		t.Fatalf("overwritten scene = %#v", scene)
	}
	if counts.rules != 0 || counts.responses != 1 || counts.scenes != 1 {
		t.Fatalf("second counts = %#v", counts)
	}
}

func TestMockLibraryFromRecordingDeduplicatesMethodHostPath(t *testing.T) {
	body := base64.StdEncoding.EncodeToString([]byte(`{"value":1}`))
	archive := contracts.NetworkReplayArchive{
		Version: 1,
		Entries: []contracts.NetworkReplayEntry{
			{
				Method:            http.MethodGet,
				URL:               "https://api.test/x?version=1",
				RequestBodySHA256: digest.Hash(nil),
				SourceFlowID:      "flow-1",
				SourceBindingID:   "binding-1",
				EvidenceRefs:      []string{},
				Response: contracts.NetworkMockResponse{
					Status:     http.StatusOK,
					Headers:    map[string][]string{"Content-Type": {"application/json"}},
					BodyBase64: body,
				},
			},
			{
				Method:            http.MethodGet,
				URL:               "https://api.test/x?version=2",
				RequestBodySHA256: digest.Hash(nil),
				SourceFlowID:      "flow-2",
				SourceBindingID:   "binding-1",
				EvidenceRefs:      []string{},
				Response: contracts.NetworkMockResponse{
					Status:     http.StatusCreated,
					Headers:    map[string][]string{"Content-Type": {"application/json"}},
					BodyBase64: body,
				},
			},
		},
	}
	library, err := MockLibraryFromRecording(archive, "录制")
	if err != nil {
		t.Fatal(err)
	}
	if len(library.Rules) != 1 {
		t.Fatalf("rules = %d, want 1", len(library.Rules))
	}
	rule := library.Rules[0]
	if len(rule.Responses) != 1 || rule.Responses[0].Name != "录制" {
		t.Fatalf("responses = %#v", rule.Responses)
	}
	if rule.Responses[0].Status != http.StatusOK {
		t.Fatalf("dedupe kept status %d, want first response", rule.Responses[0].Status)
	}
	if library.Scenes[0].Name != "录制" || library.Scenes[0].Selections[rule.RuleID] != rule.Responses[0].ResponseID {
		t.Fatalf("scene = %#v", library.Scenes[0])
	}
}

func TestMockFromRecordingCreatesSceneFromAttemptReplay(t *testing.T) {
	ctx := context.Background()
	n, workspace := mockLibraryTestNetplane(t)
	if err := n.DB.Put(ctx, "attempt", "attempt-1", workspace, contracts.Attempt{AttemptID: "attempt-1", RunID: "run-1"}); err != nil {
		t.Fatal(err)
	}
	body := base64.StdEncoding.EncodeToString([]byte(`{"value":1}`))
	archive := contracts.NetworkReplayArchive{
		Version: 1,
		Entries: []contracts.NetworkReplayEntry{{
			Method:            http.MethodGet,
			URL:               "https://api.test/x",
			RequestBodySHA256: digest.Hash(nil),
			SourceFlowID:      "flow-1",
			SourceBindingID:   "binding-1",
			EvidenceRefs:      []string{},
			Response: contracts.NetworkMockResponse{
				Status:     http.StatusOK,
				Headers:    map[string][]string{"Content-Type": {"application/json"}},
				BodyBase64: body,
			},
		}},
	}
	raw, err := json.Marshal(archive)
	if err != nil {
		t.Fatal(err)
	}
	item, err := n.Evidence.Put(ctx, workspace, "network_replay_archive", raw)
	if err != nil {
		t.Fatal(err)
	}
	recording := contracts.NetworkRecording{
		RecordingID: "recording-1",
		AttemptID:   "attempt-1",
		BindingID:   "binding-1",
		State:       "complete",
		Replay: &contracts.NetworkRecordingReplay{
			Status:            "available",
			ArchiveEvidenceID: item.EvidenceID,
			ArchiveHash:       item.Hash,
		},
	}
	if err := n.DB.Put(ctx, "network_recording", recording.RecordingID, workspace, recording); err != nil {
		t.Fatal(err)
	}
	result, err := n.MockFromRecording(ctx, workspace, "run-1", "attempt-1", "录制")
	if err != nil {
		t.Fatal(err)
	}
	if result.SceneID == "" {
		t.Fatal("scene id is empty")
	}
	scene := findMockSceneByName(result.Library.Scenes, "录制")
	if scene == nil || scene.SceneID != result.SceneID {
		t.Fatalf("scene = %#v id=%q", scene, result.SceneID)
	}
	if len(scene.Selections) != 1 {
		t.Fatalf("selections = %#v", scene.Selections)
	}
}
