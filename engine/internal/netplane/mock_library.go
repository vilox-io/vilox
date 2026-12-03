package netplane

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

const (
	mockSchemaVersion    = int64(1)
	mockDefaultSceneID   = "default"
	mockRuleSuffix       = ".mock.json"
	mockScenesFileName   = "scenes.json"
	mockNoProjectRoot    = "Library/Application Support/Vilox/mocks"
	mockDefaultSceneName = "默认"
)

var errMockFileChanged = errors.New("MOCK_FILE_CHANGED")

type mockLibraryState struct {
	Library    contracts.MockLibrary
	RuleFiles  map[string]string
	RuleHashes map[string]string
	ScenesPath string
}

type mockScenesDocument struct {
	SchemaVersion int64                 `json:"schemaVersion"`
	Scenes        []contracts.MockScene `json:"scenes"`
	ActiveSceneID string                `json:"activeSceneId"`
}

func emptyMockLibrary() contracts.MockLibrary {
	return contracts.MockLibrary{
		Rules:         []contracts.MockRule{},
		Scenes:        []contracts.MockScene{{SceneID: mockDefaultSceneID, Name: mockDefaultSceneName, Selections: map[string]any{}}},
		ActiveSceneID: mockDefaultSceneID,
		ScenesHash:    "",
	}
}

func normalizeMockLibrary(library *contracts.MockLibrary) {
	if library.Rules == nil {
		library.Rules = []contracts.MockRule{}
	}
	if library.Scenes == nil {
		library.Scenes = []contracts.MockScene{}
	}
	for index := range library.Rules {
		normalizeMockRule(&library.Rules[index])
	}
	for index := range library.Scenes {
		if library.Scenes[index].Selections == nil {
			library.Scenes[index].Selections = map[string]any{}
		}
	}
}

func normalizeMockRule(rule *contracts.MockRule) {
	if rule.Responses == nil {
		rule.Responses = []contracts.MockResponse{}
	}
	if rule.Match.QueryContains == nil {
		rule.Match.QueryContains = map[string]string{}
	}
	if rule.Match.HeaderContains == nil {
		rule.Match.HeaderContains = map[string]string{}
	}
	for index := range rule.Responses {
		if rule.Responses[index].Headers == nil && rule.Responses[index].Kind == "replace" {
			rule.Responses[index].Headers = map[string][]string{}
		}
	}
}

func (n *Netplane) mockRoot(ctx context.Context, workspace string) (string, error) {
	var ws contracts.Workspace
	_, err := n.DB.GetInWorkspace(ctx, "workspace", workspace, workspace, &ws)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	if ws.Root != "" {
		return filepath.Join(ws.Root, "mocks"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, filepath.FromSlash(mockNoProjectRoot)), nil
}

func (n *Netplane) loadMockLibrary(ctx context.Context, workspace string) (*mockLibraryState, error) {
	root, err := n.mockRoot(ctx, workspace)
	if err != nil {
		return nil, err
	}
	state := &mockLibraryState{
		Library:    emptyMockLibrary(),
		RuleFiles:  map[string]string{},
		RuleHashes: map[string]string{},
		ScenesPath: filepath.Join(root, mockScenesFileName),
	}
	if err := filepath.WalkDir(root, func(filePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), mockRuleSuffix) {
			return nil
		}
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return err
		}
		var rule contracts.MockRule
		if err := json.Unmarshal(raw, &rule); err != nil {
			return fmt.Errorf("MOCK_RULE_FILE_INVALID: %s: %w", filePath, err)
		}
		if rule.Name == "" {
			rule.Name = strings.TrimSuffix(entry.Name(), mockRuleSuffix)
		}
		rule.Hash = digest.Hash(raw)
		rule.Hits = 0
		normalizeMockRule(&rule)
		if _, duplicate := state.RuleFiles[rule.RuleID]; duplicate {
			return fmt.Errorf("MOCK_RULE_DUPLICATE_ID: %s", rule.RuleID)
		}
		state.Library.Rules = append(state.Library.Rules, rule)
		state.RuleFiles[rule.RuleID] = filePath
		state.RuleHashes[rule.RuleID] = rule.Hash
		return nil
	}); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	rawScenes, err := os.ReadFile(state.ScenesPath)
	if err == nil {
		var document mockScenesDocument
		if err := json.Unmarshal(rawScenes, &document); err != nil {
			return nil, fmt.Errorf("MOCK_SCENES_FILE_INVALID: %w", err)
		}
		if document.SchemaVersion != mockSchemaVersion {
			return nil, errors.New("MOCK_LIBRARY_SCHEMA_UNSUPPORTED")
		}
		state.Library.Scenes = document.Scenes
		state.Library.ActiveSceneID = document.ActiveSceneID
		state.Library.ScenesHash = digest.Hash(rawScenes)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	normalizeMockLibrary(&state.Library)
	sort.Slice(state.Library.Rules, func(i, j int) bool {
		left, right := state.Library.Rules[i], state.Library.Rules[j]
		if left.Match.Host != right.Match.Host {
			return left.Match.Host < right.Match.Host
		}
		if left.Name != right.Name {
			return left.Name < right.Name
		}
		return left.RuleID < right.RuleID
	})
	if err := validateMockLibrary(ctx, state); err != nil {
		return nil, err
	}
	return state, nil
}

func (n *Netplane) MockLibrary(ctx context.Context, workspace string) (contracts.MockLibrary, error) {
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockLibrary{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibrary{}, err
	}
	n.addMockHits(workspace, &state.Library)
	return state.Library, nil
}

func (n *Netplane) MockFromFlow(ctx context.Context, workspace, expectedHash, flowID, ruleID string) (contracts.MockLibraryWriteResult, error) {
	if flowID == "" {
		return contracts.MockLibraryWriteResult{}, errors.New("MOCK_FLOW_REQUIRED")
	}
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	flow, err := n.mockFlow(ctx, workspace, flowID)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	scene, err := activeMockScene(&state.Library)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	target := findMockRule(state.Library.Rules, ruleID)
	if ruleID != "" {
		if target == nil {
			return contracts.MockLibraryWriteResult{}, errors.New("NOT_FOUND")
		}
		if state.RuleHashes[ruleID] != expectedHash {
			return contracts.MockLibraryWriteResult{}, errMockFileChanged
		}
	} else if state.Library.ScenesHash != expectedHash {
		return contracts.MockLibraryWriteResult{}, errMockFileChanged
	}
	response, match, err := n.mockResponseFromFlow(ctx, workspace, flow, target, scene)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if target == nil {
		target = &contracts.MockRule{
			RuleID:    store.ID("mock_rule"),
			Name:      mockFlowName(flow.URL),
			Match:     match,
			Responses: []contracts.MockResponse{response},
		}
		state.Library.Rules = append(state.Library.Rules, *target)
		scene.Selections[target.RuleID] = response.ResponseID
	} else {
		target.Responses = append(target.Responses, response)
	}
	if err := n.writeChangedMockRule(ctx, workspace, state, target, ""); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if ruleID == "" {
		if err := n.writeMockScenes(state); err != nil {
			return contracts.MockLibraryWriteResult{}, err
		}
	}
	return n.publishMockLibrary(ctx, workspace)
}

func (n *Netplane) MockFromFlowField(ctx context.Context, workspace, expectedHash, flowID, fieldPath string, value json.RawMessage, ruleID string) (contracts.MockLibraryWriteResult, error) {
	if flowID == "" {
		return contracts.MockLibraryWriteResult{}, errors.New("MOCK_FLOW_REQUIRED")
	}
	tokens, err := pointerTokens(fieldPath)
	if err != nil || len(tokens) == 0 {
		return contracts.MockLibraryWriteResult{}, errors.New("MOCK_FIELD_PATH_INVALID")
	}
	if _, err := strictJSON(value); err != nil {
		return contracts.MockLibraryWriteResult{}, errors.New("MOCK_FIELD_VALUE_INVALID")
	}
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	flow, err := n.mockFlow(ctx, workspace, flowID)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	scene, err := activeMockScene(&state.Library)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	target := findMockRule(state.Library.Rules, ruleID)
	if ruleID != "" {
		if target == nil {
			return contracts.MockLibraryWriteResult{}, errors.New("NOT_FOUND")
		}
		if state.RuleHashes[ruleID] != expectedHash {
			return contracts.MockLibraryWriteResult{}, errMockFileChanged
		}
	} else if state.Library.ScenesHash != expectedHash {
		return contracts.MockLibraryWriteResult{}, errMockFileChanged
	}
	headers, _, _, _, err := n.mockFlowResponseMetadata(ctx, workspace, flow)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	grpc := flow.Grpc || grpcMediaType(firstHeaderValue(headers, "Content-Type"))
	protobuf := grpc || protobufMediaType(firstHeaderValue(headers, "Content-Type"))
	response := contracts.MockResponse{
		ResponseID: store.ID("mock_response"),
		Name:       mockFieldName(tokens),
		Kind:       "patch",
	}
	if protobuf {
		var schemaResponse *contracts.MockResponse
		if target != nil {
			schemaResponse = mockFlowSchemaResponse(target, scene)
		}
		if schemaResponse == nil {
			return contracts.MockLibraryWriteResult{}, errors.New("MOCK_RESPONSE_SCHEMA_REQUIRED")
		}
		response.MessageType = schemaResponse.MessageType
		response.SchemaRef = schemaResponse.SchemaRef
		response.Grpc = grpc
		response.Patches = []contracts.ProtoPatch{{Path: tokens, Op: "set", Value: value}}
	} else {
		response.JsonPatches = []contracts.JSONPatchOperation{{Op: "replace", Path: fieldPath, Value: value}}
	}
	if target == nil {
		target = &contracts.MockRule{
			RuleID:    store.ID("mock_rule"),
			Name:      mockFlowName(flow.URL),
			Match:     mockFlowMatch(flow),
			Responses: []contracts.MockResponse{response},
		}
		state.Library.Rules = append(state.Library.Rules, *target)
		scene.Selections[target.RuleID] = response.ResponseID
	} else {
		target.Responses = append(target.Responses, response)
	}
	if err := n.writeChangedMockRule(ctx, workspace, state, target, ""); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if ruleID == "" {
		if err := n.writeMockScenes(state); err != nil {
			return contracts.MockLibraryWriteResult{}, err
		}
	}
	return n.publishMockLibrary(ctx, workspace)
}

func (n *Netplane) SaveMockRule(ctx context.Context, workspace, expectedHash string, rule contracts.MockRule) (contracts.MockLibraryWriteResult, error) {
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if rule.RuleID == "" {
		rule.RuleID = store.ID("mock_rule")
	}
	if rule.Name == "" {
		rule.Name = mockFlowName(rule.Match.Path)
	}
	rule.Hash, rule.Hits = "", 0
	for index := range rule.Responses {
		if rule.Responses[index].ResponseID == "" {
			rule.Responses[index].ResponseID = store.ID("mock_response")
		}
		if rule.Responses[index].Name == "" {
			rule.Responses[index].Name = rule.Name
		}
	}
	normalizeMockRule(&rule)
	existing := findMockRule(state.Library.Rules, rule.RuleID)
	oldPath := ""
	if existing != nil {
		if state.RuleHashes[rule.RuleID] != expectedHash {
			return contracts.MockLibraryWriteResult{}, errMockFileChanged
		}
		oldPath = state.RuleFiles[rule.RuleID]
		for index := range state.Library.Rules {
			if state.Library.Rules[index].RuleID == rule.RuleID {
				state.Library.Rules[index] = rule
				break
			}
		}
	} else {
		if expectedHash != "" {
			return contracts.MockLibraryWriteResult{}, errMockFileChanged
		}
		state.Library.Rules = append(state.Library.Rules, rule)
	}
	if err := n.writeChangedMockRule(ctx, workspace, state, &rule, oldPath); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	return n.publishMockLibrary(ctx, workspace)
}

func (n *Netplane) DeleteMockRule(ctx context.Context, workspace, expectedHash, ruleID string) (contracts.MockLibraryWriteResult, error) {
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if state.RuleHashes[ruleID] != expectedHash {
		return contracts.MockLibraryWriteResult{}, errMockFileChanged
	}
	index := -1
	for candidate := range state.Library.Rules {
		if state.Library.Rules[candidate].RuleID == ruleID {
			index = candidate
			break
		}
	}
	if index < 0 {
		return contracts.MockLibraryWriteResult{}, errors.New("NOT_FOUND")
	}
	state.Library.Rules = append(state.Library.Rules[:index], state.Library.Rules[index+1:]...)
	for sceneIndex := range state.Library.Scenes {
		delete(state.Library.Scenes[sceneIndex].Selections, ruleID)
	}
	if err := validateMockLibrary(ctx, state); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if err := n.writeMockScenes(state); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if err := os.Remove(state.RuleFiles[ruleID]); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	return n.publishMockLibrary(ctx, workspace)
}

func (n *Netplane) SelectMockResponse(ctx context.Context, workspace, expectedHash, ruleID string, responseID *string) (contracts.MockLibraryWriteResult, error) {
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if state.Library.ScenesHash != expectedHash {
		return contracts.MockLibraryWriteResult{}, errMockFileChanged
	}
	rule := findMockRule(state.Library.Rules, ruleID)
	if rule == nil {
		return contracts.MockLibraryWriteResult{}, errors.New("NOT_FOUND")
	}
	if responseID != nil && findMockResponse(rule.Responses, *responseID) == nil {
		return contracts.MockLibraryWriteResult{}, errors.New("NOT_FOUND")
	}
	scene, err := activeMockScene(&state.Library)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if responseID == nil {
		scene.Selections[ruleID] = nil
	} else {
		scene.Selections[ruleID] = *responseID
	}
	if err := validateMockLibrary(ctx, state); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if err := n.writeMockScenes(state); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	return n.publishMockLibrary(ctx, workspace)
}

func (n *Netplane) SaveMockScene(ctx context.Context, workspace, expectedHash string, scene contracts.MockScene) (contracts.MockLibraryWriteResult, error) {
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if state.Library.ScenesHash != expectedHash {
		return contracts.MockLibraryWriteResult{}, errMockFileChanged
	}
	if scene.SceneID == "" {
		scene.SceneID = store.ID("mock_scene")
	}
	if scene.Selections == nil {
		scene.Selections = map[string]any{}
	}
	found := false
	for index := range state.Library.Scenes {
		if state.Library.Scenes[index].SceneID == scene.SceneID {
			state.Library.Scenes[index] = scene
			found = true
			break
		}
	}
	if !found {
		state.Library.Scenes = append(state.Library.Scenes, scene)
	}
	if err := validateMockLibrary(ctx, state); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if err := n.writeMockScenes(state); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	return n.publishMockLibrary(ctx, workspace)
}

func (n *Netplane) DeleteMockScene(ctx context.Context, workspace, expectedHash, sceneID string) (contracts.MockLibraryWriteResult, error) {
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if state.Library.ScenesHash != expectedHash {
		return contracts.MockLibraryWriteResult{}, errMockFileChanged
	}
	index := -1
	for candidate := range state.Library.Scenes {
		if state.Library.Scenes[candidate].SceneID == sceneID {
			index = candidate
			break
		}
	}
	if index < 0 {
		return contracts.MockLibraryWriteResult{}, errors.New("NOT_FOUND")
	}
	if len(state.Library.Scenes) == 1 {
		return contracts.MockLibraryWriteResult{}, errors.New("MOCK_SCENE_REQUIRED")
	}
	state.Library.Scenes = append(state.Library.Scenes[:index], state.Library.Scenes[index+1:]...)
	if state.Library.ActiveSceneID == sceneID {
		state.Library.ActiveSceneID = state.Library.Scenes[0].SceneID
	}
	if err := validateMockLibrary(ctx, state); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if err := n.writeMockScenes(state); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	return n.publishMockLibrary(ctx, workspace)
}

func (n *Netplane) ActivateMockScene(ctx context.Context, workspace, expectedHash, sceneID string) (contracts.MockLibraryWriteResult, error) {
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if state.Library.ScenesHash != expectedHash {
		return contracts.MockLibraryWriteResult{}, errMockFileChanged
	}
	found := false
	for _, scene := range state.Library.Scenes {
		if scene.SceneID == sceneID {
			found = true
			break
		}
	}
	if !found {
		return contracts.MockLibraryWriteResult{}, errors.New("NOT_FOUND")
	}
	state.Library.ActiveSceneID = sceneID
	if err := validateMockLibrary(ctx, state); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if err := n.writeMockScenes(state); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	return n.publishMockLibrary(ctx, workspace)
}

func (n *Netplane) ExportMockLibrary(ctx context.Context, workspace string) (contracts.MockLibraryExport, error) {
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockLibraryExport{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibraryExport{}, err
	}
	for index := range state.Library.Rules {
		state.Library.Rules[index].Hits = 0
	}
	raw, err := json.Marshal(state.Library)
	if err != nil {
		return contracts.MockLibraryExport{}, err
	}
	return contracts.MockLibraryExport{SchemaVersion: mockSchemaVersion, Sha256: digest.Hash(raw), Library: state.Library}, nil
}

func (n *Netplane) ImportMockLibrary(ctx context.Context, workspace, expectedHash string, schemaVersion int64, sha256 string, library contracts.MockLibrary) (contracts.MockLibraryWriteResult, error) {
	if schemaVersion != mockSchemaVersion {
		return contracts.MockLibraryWriteResult{}, errors.New("MOCK_LIBRARY_SCHEMA_UNSUPPORTED")
	}
	raw, err := json.Marshal(library)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if digest.Hash(raw) != sha256 {
		return contracts.MockLibraryWriteResult{}, errors.New("MOCK_LIBRARY_HASH_MISMATCH")
	}
	var imported contracts.MockLibrary
	if err := json.Unmarshal(raw, &imported); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	normalizeMockLibrary(&imported)
	for index := range imported.Rules {
		imported.Rules[index].Hash = ""
		imported.Rules[index].Hits = 0
	}
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	if state.Library.ScenesHash != expectedHash {
		return contracts.MockLibraryWriteResult{}, errMockFileChanged
	}
	next := &mockLibraryState{
		Library:    imported,
		RuleFiles:  map[string]string{},
		RuleHashes: map[string]string{},
		ScenesPath: state.ScenesPath,
	}
	if err := validateMockLibrary(ctx, next); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	root := filepath.Dir(state.ScenesPath)
	keep := map[string]bool{}
	for index := range imported.Rules {
		rulePath, err := mockRulePath(root, imported.Rules[index])
		if err != nil {
			return contracts.MockLibraryWriteResult{}, err
		}
		if keep[rulePath] {
			return contracts.MockLibraryWriteResult{}, errors.New("MOCK_RULE_NAME_DUPLICATE")
		}
		keep[rulePath] = true
		if err := writeMockRuleFile(rulePath, imported.Rules[index]); err != nil {
			return contracts.MockLibraryWriteResult{}, err
		}
		next.RuleFiles[imported.Rules[index].RuleID] = rulePath
	}
	if err := n.writeMockScenes(next); err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	for _, filePath := range state.RuleFiles {
		if keep[filepath.Clean(filePath)] {
			continue
		}
		if err := os.Remove(filePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return contracts.MockLibraryWriteResult{}, err
		}
	}
	return n.publishMockLibrary(ctx, workspace)
}

func (n *Netplane) writeChangedMockRule(ctx context.Context, workspace string, state *mockLibraryState, rule *contracts.MockRule, oldPath string) error {
	root := filepath.Dir(state.ScenesPath)
	rulePath, err := mockRulePath(root, *rule)
	if err != nil {
		return err
	}
	for ruleID, candidate := range state.RuleFiles {
		if ruleID != rule.RuleID && filepath.Clean(candidate) == filepath.Clean(rulePath) {
			return errors.New("MOCK_RULE_NAME_DUPLICATE")
		}
	}
	if existing := state.RuleFiles[rule.RuleID]; existing != "" {
		oldPath = existing
	}
	state.RuleFiles[rule.RuleID] = rulePath
	if err := validateMockLibrary(ctx, state); err != nil {
		return err
	}
	if err := writeMockRuleFile(rulePath, *rule); err != nil {
		return err
	}
	if oldPath != "" && filepath.Clean(oldPath) != filepath.Clean(rulePath) {
		if err := os.Remove(oldPath); err != nil {
			return err
		}
	}
	return nil
}

func (n *Netplane) writeMockScenes(state *mockLibraryState) error {
	document := mockScenesDocument{
		SchemaVersion: mockSchemaVersion,
		Scenes:        state.Library.Scenes,
		ActiveSceneID: state.Library.ActiveSceneID,
	}
	raw, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if err := writeMockFile(state.ScenesPath, raw); err != nil {
		return err
	}
	state.Library.ScenesHash = digest.Hash(raw)
	return nil
}

func writeMockRuleFile(filePath string, rule contracts.MockRule) error {
	rule.Hash, rule.Hits = "", 0
	normalizeMockRule(&rule)
	raw, err := json.MarshalIndent(rule, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return writeMockFile(filePath, raw)
}

func writeMockFile(filePath string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(filePath), ".mock-*")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if _, err := file.Write(raw); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Chmod(temp, 0o644); err != nil {
		return err
	}
	return os.Rename(temp, filePath)
}

func mockRulePath(root string, rule contracts.MockRule) (string, error) {
	host := strings.TrimSpace(rule.Match.Host)
	if host == "" || host == "." || host == ".." || strings.ContainsAny(host, `/\`) {
		return "", errors.New("MOCK_RULE_HOST_INVALID")
	}
	name := strings.TrimSpace(rule.Name)
	if name == "" {
		name = mockFlowName(rule.Match.Path)
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", errors.New("MOCK_RULE_NAME_INVALID")
	}
	return filepath.Join(root, host, name+mockRuleSuffix), nil
}

func (n *Netplane) publishMockLibrary(ctx context.Context, workspace string) (contracts.MockLibraryWriteResult, error) {
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	rules, err := compileActiveScene(ctx, state.Library)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	saved, err := n.SaveRules(ctx, workspace, rules)
	if err != nil {
		return contracts.MockLibraryWriteResult{}, err
	}
	applied, err := n.applyMockLibraryRules(ctx, workspace, saved, rules)
	if err != nil {
		return contracts.MockLibraryWriteResult{Library: state.Library, Applied: applied}, err
	}
	applyKey := mockApplyKey(state.Library, rules)
	if n.mockApplied[workspace] != applyKey {
		n.resetMockHits(workspace, state.Library)
		n.mockApplied[workspace] = applyKey
	}
	n.addMockHits(workspace, &state.Library)
	return contracts.MockLibraryWriteResult{Library: state.Library, Applied: applied}, nil
}

func mockApplyKey(library contracts.MockLibrary, rules []Rule) string {
	return library.ActiveSceneID + "\x00" + rulesHash(rules)
}

func (n *Netplane) applyMockLibraryRules(ctx context.Context, workspace string, saved RuleRevision, rules []Rule) ([]contracts.MockLibraryApplied, error) {
	sessions, err := n.Sessions(ctx, workspace)
	if err != nil {
		return nil, err
	}
	applied := []contracts.MockLibraryApplied{}
	targets := []string{}
	generations := map[string]string{}
	deferred := []contracts.MockLibraryApplied{}
	for _, session := range sessions {
		if session.State == "ended" {
			continue
		}
		if session.Owner.Kind == "manual" {
			if session.State == "active" {
				targets = append(targets, session.SessionID)
				generations[session.SessionID] = session.Generation
			}
			continue
		}
		if session.Owner.Kind == "run" && session.Handover.ManualOwner.Kind == "manual" {
			deferred = append(deferred, contracts.MockLibraryApplied{SessionID: session.SessionID, DeviceID: session.DeviceID, State: "deferred"})
		}
	}
	sort.Strings(targets)
	if len(targets) != 0 {
		receipt, applyErr := n.ApplyRevision(ctx, workspace, saved.Revision, targets, generations)
		if applyErr != nil {
			return deferred, applyErr
		}
		if receipt["state"] == "partial" {
			return deferred, errors.New("MOCK_APPLY_PARTIAL")
		}
		for _, sessionID := range targets {
			var session contracts.NetworkSession
			if _, readErr := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); readErr != nil {
				return deferred, readErr
			}
			applied = append(applied, contracts.MockLibraryApplied{SessionID: sessionID, DeviceID: session.DeviceID, State: "applied"})
		}
	}
	applied = append(applied, deferred...)
	sort.Slice(applied, func(i, j int) bool { return applied[i].SessionID < applied[j].SessionID })
	return applied, nil
}

func activeMockScene(library *contracts.MockLibrary) (*contracts.MockScene, error) {
	for index := range library.Scenes {
		if library.Scenes[index].SceneID == library.ActiveSceneID {
			return &library.Scenes[index], nil
		}
	}
	return nil, errors.New("MOCK_SCENE_NOT_FOUND")
}

func findMockRule(rules []contracts.MockRule, ruleID string) *contracts.MockRule {
	for index := range rules {
		if rules[index].RuleID == ruleID {
			return &rules[index]
		}
	}
	return nil
}

func findMockResponse(responses []contracts.MockResponse, responseID string) *contracts.MockResponse {
	for index := range responses {
		if responses[index].ResponseID == responseID {
			return &responses[index]
		}
	}
	return nil
}

func validateMockLibrary(ctx context.Context, state *mockLibraryState) error {
	if err := contracts.Validate("MockLibrary", state.Library); err != nil {
		return fmt.Errorf("INVALID_MOCK_LIBRARY: %w", err)
	}
	if len(state.Library.Scenes) == 0 {
		return errors.New("MOCK_SCENE_REQUIRED")
	}
	ruleIDs := map[string]bool{}
	predicates := map[string]string{}
	rulePaths := map[string]string{}
	for ruleIndex, rule := range state.Library.Rules {
		if rule.RuleID == "" {
			return errors.New("MOCK_RULE_ID_REQUIRED")
		}
		if ruleIDs[rule.RuleID] {
			return fmt.Errorf("MOCK_RULE_DUPLICATE_ID: %s", rule.RuleID)
		}
		ruleIDs[rule.RuleID] = true
		if strings.TrimSpace(rule.Match.Method) == "" || strings.TrimSpace(rule.Match.Host) == "" || rule.Match.Path == "" {
			return fmt.Errorf("MOCK_RULE_MATCH_REQUIRED: rules[%d].match", ruleIndex)
		}
		rulePath, err := mockRulePath(filepath.Dir(state.ScenesPath), rule)
		if err != nil {
			return err
		}
		if first, exists := rulePaths[filepath.Clean(rulePath)]; exists {
			return fmt.Errorf("MOCK_RULE_NAME_DUPLICATE: %s duplicates %s", rule.RuleID, first)
		}
		rulePaths[filepath.Clean(rulePath)] = rule.RuleID
		predicate := mockMatchKey(rule.Match)
		if first, exists := predicates[predicate]; exists {
			return fmt.Errorf("MOCK_RULE_DUPLICATE_MATCH: %s duplicates %s", rule.RuleID, first)
		}
		predicates[predicate] = rule.RuleID
		responseIDs := map[string]bool{}
		for responseIndex, response := range rule.Responses {
			if response.ResponseID == "" {
				return fmt.Errorf("MOCK_RESPONSE_ID_REQUIRED: rules[%d].responses[%d]", ruleIndex, responseIndex)
			}
			if responseIDs[response.ResponseID] {
				return fmt.Errorf("MOCK_RESPONSE_DUPLICATE_ID: rules[%d].responses[%d]", ruleIndex, responseIndex)
			}
			responseIDs[response.ResponseID] = true
			if err := validateMockResponse(ctx, response); err != nil {
				return fmt.Errorf("rules[%d].responses[%d]: %w", ruleIndex, responseIndex, err)
			}
		}
	}
	sceneIDs := map[string]bool{}
	for sceneIndex, scene := range state.Library.Scenes {
		if scene.SceneID == "" || sceneIDs[scene.SceneID] {
			return fmt.Errorf("MOCK_SCENE_DUPLICATE_ID: scenes[%d]", sceneIndex)
		}
		sceneIDs[scene.SceneID] = true
		for ruleID, raw := range scene.Selections {
			rule := findMockRule(state.Library.Rules, ruleID)
			if rule == nil {
				return fmt.Errorf("MOCK_SCENE_SELECTION_INVALID: scenes[%d].selections.%s", sceneIndex, ruleID)
			}
			if raw == nil {
				continue
			}
			responseID, ok := raw.(string)
			if !ok || findMockResponse(rule.Responses, responseID) == nil {
				return fmt.Errorf("MOCK_SCENE_SELECTION_INVALID: scenes[%d].selections.%s", sceneIndex, ruleID)
			}
		}
	}
	if !sceneIDs[state.Library.ActiveSceneID] {
		return errors.New("MOCK_SCENE_NOT_FOUND")
	}
	return nil
}

func mockMatchKey(match contracts.MockMatch) string {
	headers := map[string]string{}
	for name, value := range match.HeaderContains {
		headers[http.CanonicalHeaderKey(name)] = value
	}
	canonical := contracts.MockMatch{Method: strings.ToUpper(match.Method), Host: strings.ToLower(match.Host), Path: match.Path, QueryContains: match.QueryContains, HeaderContains: headers}
	raw, _ := json.Marshal(canonical)
	return string(raw)
}

func validateMockResponse(ctx context.Context, response contracts.MockResponse) error {
	switch response.Kind {
	case "replace":
		switch response.BodyKind {
		case "json":
			if response.Body != "" && !json.Valid([]byte(response.Body)) {
				return errors.New("MOCK_RESPONSE_JSON_INVALID")
			}
		case "text":
			if !utf8.ValidString(response.Body) {
				return errors.New("MOCK_RESPONSE_TEXT_INVALID")
			}
		case "protobuf":
			if response.MessageType == "" || response.SchemaRef == "" {
				return errors.New("MOCK_RESPONSE_SCHEMA_REQUIRED")
			}
			if !json.Valid([]byte(response.Body)) {
				return errors.New("MOCK_RESPONSE_JSON_INVALID")
			}
			schemas, err := LoadProto(ctx, nil, nil, response.SchemaRef)
			if err != nil {
				return fmt.Errorf("MOCK_RESPONSE_ENCODE_FAILED: %w", err)
			}
			if _, err = schemas.FromJSON(response.MessageType, []byte(response.Body)); err != nil {
				return fmt.Errorf("MOCK_RESPONSE_ENCODE_FAILED: %w", err)
			}
		case "binaryBase64":
			if _, err := base64.StdEncoding.Strict().DecodeString(response.Body); err != nil {
				return errors.New("MOCK_RESPONSE_BASE64_INVALID")
			}
		default:
			return errors.New("MOCK_RESPONSE_BODY_KIND_INVALID")
		}
	case "patch":
		if len(response.JsonPatches) != 0 {
			rule := Rule{Action: "jsonPatch", JsonPatches: response.JsonPatches}
			if err := validateJSONPatchRule(rule); err != nil {
				return err
			}
			return nil
		}
		if len(response.Patches) != 0 {
			if response.MessageType == "" || response.SchemaRef == "" {
				return errors.New("MOCK_RESPONSE_SCHEMA_REQUIRED")
			}
			schemas, err := LoadProto(ctx, nil, nil, response.SchemaRef)
			if err != nil {
				return fmt.Errorf("MOCK_RESPONSE_ENCODE_FAILED: %w", err)
			}
			for index, patch := range response.Patches {
				if _, err = schemas.patchMessage(response.MessageType, nil, response.Patches[:index+1]); err != nil {
					return fmt.Errorf("MOCK_RESPONSE_ENCODE_FAILED: %s: %w", strings.Join(patch.Path, "."), err)
				}
			}
			return nil
		}
		return errors.New("MOCK_RESPONSE_PATCH_REQUIRED")
	default:
		return errors.New("MOCK_RESPONSE_KIND_INVALID")
	}
	return nil
}

func compileActiveScene(ctx context.Context, library contracts.MockLibrary) ([]Rule, error) {
	scene, err := activeMockScene(&library)
	if err != nil {
		return nil, err
	}
	rules := []Rule{}
	for _, mockRule := range library.Rules {
		raw, selected := scene.Selections[mockRule.RuleID]
		if !selected || raw == nil {
			continue
		}
		responseID, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("MOCK_SCENE_SELECTION_INVALID: %s", mockRule.RuleID)
		}
		response := findMockResponse(mockRule.Responses, responseID)
		if response == nil {
			return nil, fmt.Errorf("MOCK_SCENE_SELECTION_INVALID: %s", mockRule.RuleID)
		}
		compiled, err := compileMockResponse(ctx, mockRule.Match, *response)
		if err != nil {
			return nil, err
		}
		compiled.ID = mockRule.RuleID
		rules = append(rules, compiled)
	}
	if err := ValidateRules(ctx, rules); err != nil {
		return nil, err
	}
	return rules, nil
}

func compileMockResponse(ctx context.Context, match contracts.MockMatch, response contracts.MockResponse) (Rule, error) {
	rule := Rule{ID: "", Method: strings.ToUpper(match.Method), Host: match.Host, Path: match.Path,
		Query: match.QueryContains, RequestHeaders: match.HeaderContains, DelayMs: response.DelayMs}
	switch response.Kind {
	case "replace":
		rule.Action = "mock"
		rule.Status = response.Status
		rule.Headers = cloneHeaderValues(response.Headers)
		switch response.BodyKind {
		case "json", "text":
			rule.Body = response.Body
		case "protobuf":
			if response.MessageType == "" || response.SchemaRef == "" {
				return Rule{}, errors.New("MOCK_RESPONSE_SCHEMA_REQUIRED")
			}
			schemas, err := LoadProto(ctx, nil, nil, response.SchemaRef)
			if err != nil {
				return Rule{}, fmt.Errorf("MOCK_RESPONSE_ENCODE_FAILED: %w", err)
			}
			if _, err = schemas.FromJSON(response.MessageType, []byte(response.Body)); err != nil {
				return Rule{}, fmt.Errorf("MOCK_RESPONSE_ENCODE_FAILED: %w", err)
			}
			rule.Body = response.Body
			rule.MessageType = response.MessageType
			rule.SchemaDescriptorBase64 = response.SchemaRef
		case "binaryBase64":
			rule.BodyBase64 = response.Body
		default:
			return Rule{}, errors.New("MOCK_RESPONSE_BODY_KIND_INVALID")
		}
		if grpcMediaType(firstHeaderValue(response.Headers, "Content-Type")) || len(response.Trailers) != 0 || response.GrpcStatus != 0 {
			rule.Grpc = true
			rule.Trailers = cloneHeaderValues(response.Trailers)
			if rule.Trailers == nil {
				rule.Trailers = map[string][]string{}
			}
			rule.Trailers["grpc-status"] = []string{strconv.FormatInt(response.GrpcStatus, 10)}
			trailersOnly := strings.TrimSpace(response.Body) == ""
			rule.GrpcTrailersOnly = &trailersOnly
		}
	case "patch":
		if len(response.JsonPatches) != 0 {
			rule.Action = "jsonPatch"
			rule.JsonPatches = append([]contracts.JSONPatchOperation{}, response.JsonPatches...)
			return rule, nil
		}
		if len(response.Patches) != 0 {
			rule.Action = "patch"
			rule.Patches = append([]contracts.ProtoPatch{}, response.Patches...)
			rule.MessageType = response.MessageType
			rule.SchemaDescriptorBase64 = response.SchemaRef
			rule.Grpc = response.Grpc
			return rule, nil
		}
		return Rule{}, errors.New("MOCK_RESPONSE_PATCH_REQUIRED")
	default:
		return Rule{}, errors.New("MOCK_RESPONSE_KIND_INVALID")
	}
	return rule, nil
}

func cloneHeaderValues(source map[string][]string) map[string][]string {
	if source == nil {
		return nil
	}
	result := make(map[string][]string, len(source))
	for name, values := range source {
		result[name] = append([]string{}, values...)
	}
	return result
}

func firstHeaderValue(headers map[string][]string, name string) string {
	for key, values := range headers {
		if strings.EqualFold(key, name) && len(values) != 0 {
			return values[0]
		}
	}
	return ""
}

func mockFlowName(raw string) string {
	parsed, err := url.Parse(raw)
	if err == nil && parsed.Path != "" {
		name := path.Base(parsed.Path)
		if name != "." && name != "/" && name != "" {
			return name
		}
		return parsed.Path
	}
	return raw
}

func mockFieldName(tokens []string) string {
	if len(tokens) == 0 {
		return "patch"
	}
	return tokens[len(tokens)-1]
}

func (n *Netplane) mockFlow(ctx context.Context, workspace, flowID string) (contracts.Flow, error) {
	var flow contracts.Flow
	if _, err := n.DB.GetInWorkspace(ctx, "flow", flowID, workspace, &flow); err != nil {
		return contracts.Flow{}, err
	}
	return flow, nil
}

func (n *Netplane) mockResponseFromFlow(ctx context.Context, workspace string, flow contracts.Flow, rule *contracts.MockRule, scene *contracts.MockScene) (contracts.MockResponse, contracts.MockMatch, error) {
	match := mockFlowMatch(flow)
	if match.Host == "" || match.Path == "" {
		return contracts.MockResponse{}, contracts.MockMatch{}, errors.New("MOCK_FLOW_URL_INVALID")
	}
	headers, trailers, status, grpcTrailersOnly, err := n.mockFlowResponseMetadata(ctx, workspace, flow)
	if err != nil {
		return contracts.MockResponse{}, contracts.MockMatch{}, err
	}
	rawBody, bodyHash, bodySize := flow.ResponseBodyRef, flow.ResponseHash, flow.ResponseSize
	if flow.DeliveredResponseBodyRef != "" {
		rawBody, bodyHash, bodySize = flow.DeliveredResponseBodyRef, flow.DeliveredResponseHash, flow.DeliveredResponseSize
	}
	body := []byte{}
	if rawBody != "" {
		readBody, item, release, readErr := n.Evidence.ReadOwned(ctx, rawBody, workspace)
		if readErr != nil {
			return contracts.MockResponse{}, contracts.MockMatch{}, readErr
		}
		defer release()
		body = readBody
		if item.Truncated || bodyHash != "" && (item.Hash != bodyHash || item.Size != bodySize) {
			return contracts.MockResponse{}, contracts.MockMatch{}, errors.New("MOCK_FLOW_BODY_MISMATCH")
		}
	}
	contentType := firstHeaderValue(headers, "Content-Type")
	if contentType == "" {
		contentType = flow.ResponseContentType
	}
	contentEncoding := firstHeaderValue(headers, "Content-Encoding")
	if contentEncoding == "" {
		contentEncoding = flow.ResponseContentEncoding
	}
	grpc := flow.Grpc || grpcMediaType(contentType)
	decoded := body
	if !grpc && contentEncoding != "" && contentEncoding != "identity" {
		if value, decodeErr := DecodeHTTPContent(body, contentEncoding); decodeErr == nil {
			decoded = value
		}
	}
	response := contracts.MockResponse{Kind: "replace", ResponseID: store.ID("mock_response"), Name: mockFlowName(flow.URL), Status: status, Headers: mockResponseHeaders(headers), Body: string(decoded), BodyKind: "binaryBase64"}
	schemaResponse := mockFlowSchemaResponse(rule, scene)
	if grpc || protobufMediaType(contentType) {
		if schemaResponse != nil {
			payload := body
			if grpc {
				payload, err = DecodeUnary(body, firstHeaderValue(headers, "Grpc-Encoding"))
			}
			if err == nil {
				schemas, loadErr := LoadProto(ctx, nil, nil, schemaResponse.SchemaRef)
				if loadErr == nil {
					var encoded []byte
					encoded, err = schemas.ToJSON(schemaResponse.MessageType, payload)
					if err == nil {
						response.Body = string(encoded)
						response.BodyKind = "protobuf"
						response.MessageType = schemaResponse.MessageType
						response.SchemaRef = schemaResponse.SchemaRef
					}
				}
			}
		}
		if response.BodyKind == "binaryBase64" && !grpc {
			response.Body = base64.StdEncoding.EncodeToString(decoded)
		} else if response.BodyKind == "binaryBase64" {
			response.Body = base64.StdEncoding.EncodeToString(body)
		}
	} else if jsonMediaType(contentType) && (len(decoded) == 0 || json.Valid(decoded)) {
		response.BodyKind = "json"
	} else if strings.HasPrefix(strings.ToLower(contentType), "text/") && utf8.Valid(decoded) {
		response.BodyKind = "text"
	} else {
		response.Body = base64.StdEncoding.EncodeToString(decoded)
	}
	if grpc {
		response.Trailers = mockResponseTrailers(trailers)
		statusValue := mockGRPCStatus(firstHeaderValue(headers, "Grpc-Status"), firstHeaderValue(response.Trailers, "grpc-status"), flow.GrpcStatus)
		response.GrpcStatus = statusValue
		response.Trailers["grpc-status"] = []string{strconv.FormatInt(statusValue, 10)}
		for _, name := range []string{"grpc-status", "grpc-message", "grpc-status-details-bin"} {
			for key, values := range response.Headers {
				if strings.EqualFold(key, name) {
					response.Trailers[strings.ToLower(name)] = append([]string{}, values...)
					delete(response.Headers, key)
				}
			}
		}
		if grpcTrailersOnly == nil || !*grpcTrailersOnly {
			delete(response.Headers, "Trailer")
		}
	}
	return response, match, nil
}

func mockFlowMatch(flow contracts.Flow) contracts.MockMatch {
	parsed, err := url.Parse(flow.URL)
	if err != nil {
		return contracts.MockMatch{}
	}
	return contracts.MockMatch{Method: strings.ToUpper(flow.Method), Host: parsed.Hostname(), Path: parsed.Path}
}

func (n *Netplane) mockFlowResponseMetadata(ctx context.Context, workspace string, flow contracts.Flow) (map[string][]string, map[string][]string, int64, *bool, error) {
	status := flow.Status
	headers := map[string][]string{}
	for name, value := range flow.DeliveredResponseHeaders {
		headers[name] = []string{value}
	}
	if len(headers) == 0 {
		for name, value := range flow.ResponseHeaders {
			headers[name] = []string{value}
		}
	}
	trailers := map[string][]string{}
	for name, value := range flow.ResponseTrailers {
		trailers[name] = []string{value}
	}
	var grpcTrailersOnly *bool
	if flow.ExchangeRef != "" {
		raw, _, release, err := n.Evidence.ReadOwned(ctx, flow.ExchangeRef, workspace)
		if err != nil {
			return nil, nil, 0, nil, err
		}
		defer release()
		var exchange contracts.NetworkExchange
		if err = contracts.DecodeJSON(raw, &exchange); err != nil {
			return nil, nil, 0, nil, err
		}
		response := exchange.DeliveredResponse
		if response.Status == 0 {
			response = exchange.Response
		}
		if response.Status != 0 {
			status = response.Status
		}
		if len(response.Headers) != 0 {
			headers = cloneHeaderValues(response.Headers)
		}
		if len(response.Trailers) != 0 {
			trailers = cloneHeaderValues(response.Trailers)
		}
		grpcTrailersOnly = response.GrpcTrailersOnly
	}
	return headers, trailers, status, grpcTrailersOnly, nil
}

func mockFlowSchemaResponse(rule *contracts.MockRule, scene *contracts.MockScene) *contracts.MockResponse {
	if rule == nil {
		return nil
	}
	if raw, ok := scene.Selections[rule.RuleID]; ok {
		if responseID, valid := raw.(string); valid {
			if response := findMockResponse(rule.Responses, responseID); response != nil && response.BodyKind == "protobuf" {
				return response
			}
		}
	}
	for index := range rule.Responses {
		if rule.Responses[index].BodyKind == "protobuf" && rule.Responses[index].MessageType != "" && rule.Responses[index].SchemaRef != "" {
			return &rule.Responses[index]
		}
	}
	return nil
}

func protobufMediaType(contentType string) bool {
	name, _, err := mime.ParseMediaType(contentType)
	return err == nil && (name == "application/protobuf" || name == "application/x-protobuf" || name == "application/vnd.google.protobuf")
}

func mockResponseHeaders(source map[string][]string) map[string][]string {
	result := map[string][]string{}
	for name, values := range source {
		switch strings.ToLower(name) {
		case "content-length", "content-encoding", "transfer-encoding":
			continue
		}
		result[http.CanonicalHeaderKey(name)] = append([]string{}, values...)
	}
	return result
}

func mockResponseTrailers(source map[string][]string) map[string][]string {
	result := map[string][]string{}
	for name, values := range source {
		result[strings.ToLower(name)] = append([]string{}, values...)
	}
	return result
}

func mockGRPCStatus(values ...string) int64 {
	for _, raw := range values {
		if raw == "" {
			continue
		}
		value, err := strconv.ParseInt(raw, 10, 64)
		if err == nil && value >= 0 && value <= 16 {
			return value
		}
	}
	return 0
}

func (n *Netplane) resetMockHits(workspace string, library contracts.MockLibrary) {
	hits := map[string]*atomic.Int64{}
	scene, err := activeMockScene(&library)
	if err == nil {
		for ruleID, raw := range scene.Selections {
			if raw == nil {
				continue
			}
			if _, ok := raw.(string); ok {
				hits[ruleID] = &atomic.Int64{}
			}
		}
	}
	n.mockHitsMu.Lock()
	n.mockHits[workspace] = hits
	n.mockHitsMu.Unlock()
}

func (n *Netplane) addMockHits(workspace string, library *contracts.MockLibrary) {
	n.mockHitsMu.RLock()
	hits := n.mockHits[workspace]
	for index := range library.Rules {
		if counter := hits[library.Rules[index].RuleID]; counter != nil {
			library.Rules[index].Hits = counter.Load()
		} else {
			library.Rules[index].Hits = 0
		}
	}
	n.mockHitsMu.RUnlock()
}

func (n *Netplane) recordMockHit(workspace, ruleID string) {
	if ruleID == "" {
		return
	}
	n.mockHitsMu.RLock()
	counter := n.mockHits[workspace][ruleID]
	n.mockHitsMu.RUnlock()
	if counter != nil {
		counter.Add(1)
	}
}

func (n *Netplane) compileNamedMocks(ctx context.Context, workspace string, selections []contracts.MockSelection) ([]Rule, error) {
	n.mockMu.Lock()
	defer n.mockMu.Unlock()
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return nil, err
	}
	rules := make([]Rule, 0, len(selections))
	for _, selection := range selections {
		var rule *contracts.MockRule
		for index := range state.Library.Rules {
			if state.Library.Rules[index].Name == selection.RuleName {
				rule = &state.Library.Rules[index]
				break
			}
		}
		if rule == nil {
			return nil, fmt.Errorf("MOCK_RULE_NOT_FOUND: %s", selection.RuleName)
		}
		response := findMockResponseByName(rule.Responses, selection.ResponseName)
		if response == nil {
			return nil, fmt.Errorf("MOCK_RESPONSE_NOT_FOUND: %s/%s", selection.RuleName, selection.ResponseName)
		}
		compiled, err := compileMockResponse(ctx, rule.Match, *response)
		if err != nil {
			return nil, err
		}
		compiled.ID = rule.RuleID
		rules = append(rules, compiled)
	}
	return rules, nil
}

func findMockResponseByName(responses []contracts.MockResponse, name string) *contracts.MockResponse {
	for index := range responses {
		if responses[index].Name == name {
			return &responses[index]
		}
	}
	return nil
}
