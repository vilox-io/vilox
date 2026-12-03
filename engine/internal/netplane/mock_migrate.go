package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/store"
)

type mockMigrationDocument struct {
	Library contracts.MockLibrary            `json:"library"`
	Skipped []contracts.MockMigrationSkipped `json:"skipped,omitempty"`
}

type mockMergeCounts struct {
	rules     int64
	responses int64
	scenes    int64
}

func (n *Netplane) MockMigrate(ctx context.Context, workspace, pluginID, migrationID string, input []byte) (contracts.MockMigrationResult, error) {
	if pluginID == "" || migrationID == "" || !json.Valid(input) {
		return contracts.MockMigrationResult{}, errors.New("INVALID_METHOD_PARAMETERS")
	}
	manager := extensions.Manager{Root: n.DB.Root, Kind: "cli"}
	packages, err := manager.List()
	if err != nil {
		return contracts.MockMigrationResult{}, err
	}
	var command, version string
	for _, plugin := range packages {
		if plugin.ID != pluginID {
			continue
		}
		version = plugin.Version
		for _, migration := range plugin.Migrations {
			if migration.ID == migrationID {
				command = migration.Command
				break
			}
		}
	}
	if command == "" {
		return contracts.MockMigrationResult{}, errors.New("PLUGIN_MIGRATION_NOT_FOUND")
	}
	_, output, err := manager.RunCommand(ctx, pluginID, version, command, input)
	if err != nil {
		return contracts.MockMigrationResult{}, err
	}
	rawOutput, err := json.Marshal(output)
	if err != nil {
		return contracts.MockMigrationResult{}, err
	}
	var document mockMigrationDocument
	if err := json.Unmarshal(rawOutput, &document); err != nil {
		return contracts.MockMigrationResult{}, errors.New("PLUGIN_MIGRATION_OUTPUT_INVALID")
	}
	library, _, counts, err := n.mergeMockImport(ctx, workspace, document.Library)
	if err != nil {
		return contracts.MockMigrationResult{}, err
	}
	skipped := document.Skipped
	if skipped == nil {
		skipped = []contracts.MockMigrationSkipped{}
	}
	return contracts.MockMigrationResult{
		Library:  library,
		Imported: contracts.MockMigrationImport{Rules: counts.rules, Responses: counts.responses, Scenes: counts.scenes},
		Skipped:  skipped,
	}, nil
}

func (n *Netplane) MockFromRecording(ctx context.Context, workspace, runID, attemptID, sceneName string) (contracts.MockFromRecordingResult, error) {
	sceneName = strings.TrimSpace(sceneName)
	if runID == "" || attemptID == "" || sceneName == "" {
		return contracts.MockFromRecordingResult{}, errors.New("INVALID_METHOD_PARAMETERS")
	}
	var attempt contracts.Attempt
	if _, err := n.DB.GetInWorkspace(ctx, "attempt", attemptID, workspace, &attempt); err != nil {
		return contracts.MockFromRecordingResult{}, err
	}
	if attempt.RunID != runID {
		return contracts.MockFromRecordingResult{}, errors.New("MOCK_ATTEMPT_RUN_MISMATCH")
	}
	archive, err := n.attemptReplayArchive(ctx, workspace, attemptID)
	if err != nil {
		return contracts.MockFromRecordingResult{}, err
	}
	imported, err := MockLibraryFromRecording(archive, sceneName)
	if err != nil {
		return contracts.MockFromRecordingResult{}, err
	}
	library, sceneIDs, _, err := n.mergeMockImport(ctx, workspace, imported)
	if err != nil {
		return contracts.MockFromRecordingResult{}, err
	}
	sceneID := sceneIDs[sceneName]
	if sceneID == "" {
		for _, scene := range library.Scenes {
			if scene.Name == sceneName {
				sceneID = scene.SceneID
				break
			}
		}
	}
	if sceneID == "" {
		return contracts.MockFromRecordingResult{}, errors.New("MOCK_SCENE_NOT_FOUND")
	}
	return contracts.MockFromRecordingResult{Library: library, SceneID: sceneID}, nil
}

func (n *Netplane) attemptReplayArchive(ctx context.Context, workspace, attemptID string) (contracts.NetworkReplayArchive, error) {
	documents, err := n.DB.List(ctx, "network_recording", workspace)
	if err != nil {
		return contracts.NetworkReplayArchive{}, err
	}
	archive := contracts.NetworkReplayArchive{Version: 1, Entries: []contracts.NetworkReplayEntry{}}
	for _, document := range documents {
		var recording contracts.NetworkRecording
		if err := contracts.DecodeJSON(document, &recording); err != nil {
			return contracts.NetworkReplayArchive{}, err
		}
		if recording.AttemptID != attemptID || recording.State != "complete" || recording.Replay == nil || recording.Replay.Status != "available" || recording.Replay.ArchiveEvidenceID == "" {
			continue
		}
		body, item, release, err := n.Evidence.ReadOwned(ctx, recording.Replay.ArchiveEvidenceID, workspace)
		if err != nil {
			return contracts.NetworkReplayArchive{}, err
		}
		if item.Kind != "network_replay_archive" || item.Truncated || item.Hash != recording.Replay.ArchiveHash {
			release()
			return contracts.NetworkReplayArchive{}, errors.New("MOCK_RECORDING_ARCHIVE_MISMATCH")
		}
		var replay contracts.NetworkReplayArchive
		err = contracts.DecodeJSON(body, &replay)
		if err == nil {
			err = contracts.Validate("NetworkReplayArchive", replay)
		}
		release()
		if err != nil {
			return contracts.NetworkReplayArchive{}, err
		}
		archive.Entries = append(archive.Entries, replay.Entries...)
	}
	if len(archive.Entries) == 0 {
		return contracts.NetworkReplayArchive{}, errors.New("MOCK_RECORDING_NOT_FOUND")
	}
	return archive, nil
}

func (n *Netplane) mergeMockImport(ctx context.Context, workspace string, imported contracts.MockLibrary) (contracts.MockLibrary, map[string]string, mockMergeCounts, error) {
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockLibrary{}, nil, mockMergeCounts{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibrary{}, nil, mockMergeCounts{}, err
	}
	normalizeMockLibrary(&imported)
	counts := mockMergeCounts{}
	ruleMap := map[string]string{}
	responseMap := map[string]map[string]string{}
	changed := map[string]bool{}
	matches := map[string]string{}
	for index := range state.Library.Rules {
		matches[mockMatchKey(state.Library.Rules[index].Match)] = state.Library.Rules[index].RuleID
	}
	for index := range imported.Rules {
		incoming := imported.Rules[index]
		normalizeMockRule(&incoming)
		incoming.Hash, incoming.Hits = "", 0
		importedID := incoming.RuleID
		if importedID == "" {
			importedID = fmt.Sprintf("#%d", index)
		}
		key := mockMatchKey(incoming.Match)
		if targetID := matches[key]; targetID != "" {
			target := findMockRule(state.Library.Rules, targetID)
			if target == nil {
				return contracts.MockLibrary{}, nil, mockMergeCounts{}, errors.New("MOCK_RULE_ID_REQUIRED")
			}
			responseMap[importedID] = mergeMockResponses(target, incoming.Responses)
			ruleMap[importedID] = target.RuleID
			changed[target.RuleID] = true
			counts.responses += int64(len(incoming.Responses))
			continue
		}
		if incoming.RuleID == "" || mockRuleIDExists(state.Library.Rules, incoming.RuleID) {
			incoming.RuleID = store.ID("mock_rule")
		}
		if strings.TrimSpace(incoming.Name) == "" {
			incoming.Name = mockFlowName(incoming.Match.Path)
		}
		incoming.Name = uniqueMockMergeRuleName(&state.Library, incoming.Match.Host, incoming.Name)
		responseMap[importedID] = uniqueMockResponses(&incoming)
		state.Library.Rules = append(state.Library.Rules, incoming)
		target := &state.Library.Rules[len(state.Library.Rules)-1]
		matches[key] = target.RuleID
		ruleMap[importedID] = target.RuleID
		changed[target.RuleID] = true
		counts.rules++
		counts.responses += int64(len(incoming.Responses))
	}
	sceneIDs := map[string]string{}
	for index := range state.Library.Scenes {
		sceneIDs[state.Library.Scenes[index].Name] = state.Library.Scenes[index].SceneID
	}
	scenesChanged := false
	for _, scene := range imported.Scenes {
		name := strings.TrimSpace(scene.Name)
		if name == "" {
			continue
		}
		selections := map[string]any{}
		for importedRuleID, raw := range scene.Selections {
			localRuleID := ruleMap[importedRuleID]
			if localRuleID == "" {
				continue
			}
			if raw == nil {
				selections[localRuleID] = nil
				continue
			}
			responseID, ok := raw.(string)
			if !ok || responseID == "" {
				continue
			}
			if mapped := responseMap[importedRuleID][responseID]; mapped != "" {
				selections[localRuleID] = mapped
			}
		}
		existing := findMockSceneByName(state.Library.Scenes, name)
		if existing != nil {
			existing.Selections = selections
			sceneIDs[name] = existing.SceneID
		} else {
			sceneID := scene.SceneID
			if sceneID == "" || mockSceneIDExists(state.Library.Scenes, sceneID) {
				sceneID = store.ID("mock_scene")
			}
			state.Library.Scenes = append(state.Library.Scenes, contracts.MockScene{SceneID: sceneID, Name: name, Selections: selections})
			sceneIDs[name] = sceneID
		}
		scenesChanged = true
		counts.scenes++
	}
	if err := validateMockLibrary(ctx, state); err != nil {
		return contracts.MockLibrary{}, nil, mockMergeCounts{}, err
	}
	ruleIDs := make([]string, 0, len(changed))
	for ruleID := range changed {
		ruleIDs = append(ruleIDs, ruleID)
	}
	sort.Strings(ruleIDs)
	for _, ruleID := range ruleIDs {
		rule := findMockRule(state.Library.Rules, ruleID)
		if rule == nil {
			return contracts.MockLibrary{}, nil, mockMergeCounts{}, errors.New("MOCK_RULE_ID_REQUIRED")
		}
		if err := n.writeChangedMockRule(ctx, workspace, state, rule, ""); err != nil {
			return contracts.MockLibrary{}, nil, mockMergeCounts{}, err
		}
	}
	if scenesChanged {
		if err := n.writeMockScenes(state); err != nil {
			return contracts.MockLibrary{}, nil, mockMergeCounts{}, err
		}
	}
	result, err := n.publishMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibrary{}, nil, mockMergeCounts{}, err
	}
	return result.Library, sceneIDs, counts, nil
}

func mergeMockResponses(target *contracts.MockRule, responses []contracts.MockResponse) map[string]string {
	mapping := map[string]string{}
	for _, response := range responses {
		importedID := response.ResponseID
		if response.Name == "" {
			response.Name = target.Name
		}
		response.ResponseID = uniqueMockResponseID(target.Responses, response.ResponseID)
		response.Name = uniqueMockResponseNameIn(target.Responses, response.Name)
		target.Responses = append(target.Responses, response)
		if importedID != "" {
			mapping[importedID] = response.ResponseID
		}
	}
	return mapping
}

func uniqueMockResponses(rule *contracts.MockRule) map[string]string {
	mapping := map[string]string{}
	for index := range rule.Responses {
		importedID := rule.Responses[index].ResponseID
		rule.Responses[index].ResponseID = uniqueMockResponseID(rule.Responses[:index], rule.Responses[index].ResponseID)
		rule.Responses[index].Name = uniqueMockResponseNameIn(rule.Responses[:index], rule.Responses[index].Name)
		if importedID != "" {
			mapping[importedID] = rule.Responses[index].ResponseID
		}
	}
	return mapping
}

func uniqueMockResponseID(existing []contracts.MockResponse, responseID string) string {
	if responseID == "" {
		return store.ID("mock_response")
	}
	base := responseID
	for index := 2; mockResponseIDExists(existing, responseID); index++ {
		responseID = base + "-" + strconv.Itoa(index)
	}
	return responseID
}

func uniqueMockResponseNameIn(existing []contracts.MockResponse, name string) string {
	if strings.TrimSpace(name) == "" {
		name = "response"
	}
	candidate := name
	for index := 2; mockResponseNameExists(existing, candidate); index++ {
		candidate = name + " (" + strconv.Itoa(index) + ")"
	}
	return candidate
}

func mockResponseIDExists(existing []contracts.MockResponse, responseID string) bool {
	for _, response := range existing {
		if response.ResponseID == responseID {
			return true
		}
	}
	return false
}

func mockResponseNameExists(existing []contracts.MockResponse, name string) bool {
	for _, response := range existing {
		if response.Name == name {
			return true
		}
	}
	return false
}

func uniqueMockMergeRuleName(library *contracts.MockLibrary, host, name string) string {
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\\", "_")
	if name == "" || name == "." || name == ".." {
		name = "rule"
	}
	candidate := name
	for index := 2; mockRuleNameExists(library, host, candidate); index++ {
		candidate = name + " (" + strconv.Itoa(index) + ")"
	}
	return candidate
}

func mockRuleNameExists(library *contracts.MockLibrary, host, name string) bool {
	for _, rule := range library.Rules {
		if strings.EqualFold(rule.Match.Host, host) && strings.EqualFold(rule.Name, name) {
			return true
		}
	}
	return false
}

func mockRuleIDExists(rules []contracts.MockRule, ruleID string) bool {
	for _, rule := range rules {
		if rule.RuleID == ruleID {
			return true
		}
	}
	return false
}

func mockSceneIDExists(scenes []contracts.MockScene, sceneID string) bool {
	for _, scene := range scenes {
		if scene.SceneID == sceneID {
			return true
		}
	}
	return false
}

func findMockSceneByName(scenes []contracts.MockScene, name string) *contracts.MockScene {
	for index := range scenes {
		if scenes[index].Name == name {
			return &scenes[index]
		}
	}
	return nil
}
