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
	"sync"
	"unicode/utf8"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/digest"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const (
	mockDefaultSceneID   = "default"
	mockRuleSuffix       = ".mock.json"
	mockScenesFileName   = "scenes.json"
	mockDefaultSceneName = "默认"
)

var (
	errMockFileChanged = errors.New("MOCK_FILE_CHANGED")
	mockWriteMu        sync.Mutex
)

type mockLibraryState struct {
	Library    contracts.MockLibrary
	RuleFiles  map[string]string
	RuleHashes map[string]string
	ScenesPath string
}

type mockScenesDocument struct {
	Scenes        []contracts.MockScene `json:"scenes"`
	ActiveSceneID string                `json:"activeSceneId"`
}

func emptyMockLibrary() contracts.MockLibrary {
	return contracts.MockLibrary{
		Rules:         []contracts.MockRule{},
		Scenes:        []contracts.MockScene{{SceneID: mockDefaultSceneID, Name: mockDefaultSceneName, Selections: map[string]any{}}},
		ActiveSceneID: mockDefaultSceneID,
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
	if _, err := n.DB.GetInWorkspace(ctx, "workspace", workspace, workspace, &ws); err != nil {
		return "", err
	}
	return filepath.Join(ws.Root, "mocks"), nil
}

// DecodeMockRule returns the rule used for execution. The library adds its
// edit hash separately; whitespace and hit counts are not rule inputs.
func DecodeMockRule(filePath string, raw []byte) (contracts.MockRule, error) {
	var rule contracts.MockRule
	if err := json.Unmarshal(raw, &rule); err != nil {
		return contracts.MockRule{}, fmt.Errorf("MOCK_RULE_FILE_INVALID: %s: %w", filePath, err)
	}
	if rule.Name == "" {
		rule.Name = strings.TrimSuffix(filepath.Base(filePath), mockRuleSuffix)
	}
	rule.Hash, rule.Hits = "", 0
	normalizeMockRule(&rule)
	return rule, nil
}

func readMockLibrary(root string) (*mockLibraryState, error) {
	// The library may be read from a saved run. Keep rule and scene reads
	// inside that input tree even when a file is a symlink.
	workspace, err := os.OpenRoot(filepath.Dir(root))
	if err != nil {
		return nil, err
	}
	defer workspace.Close()
	state := &mockLibraryState{
		Library:    emptyMockLibrary(),
		RuleFiles:  map[string]string{},
		RuleHashes: map[string]string{},
		ScenesPath: filepath.Join(root, mockScenesFileName),
	}
	dir := filepath.Base(root)
	if err := fs.WalkDir(workspace.FS(), dir, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), mockRuleSuffix) {
			return nil
		}
		raw, err := workspace.ReadFile(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		filePath := filepath.Join(workspace.Name(), filepath.FromSlash(name))
		rule, err := DecodeMockRule(filePath, raw)
		if err != nil {
			return err
		}
		rule.Hash = digest.Hash(raw)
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
	rawScenes, err := workspace.ReadFile(filepath.Join(dir, mockScenesFileName))
	if err == nil {
		var document mockScenesDocument
		if err := json.Unmarshal(rawScenes, &document); err != nil {
			return nil, fmt.Errorf("MOCK_SCENES_FILE_INVALID: %w", err)
		}
		state.Library.Scenes = document.Scenes
		state.Library.ActiveSceneID = document.ActiveSceneID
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
	return state, nil
}

func (n *Netplane) loadMockLibrary(ctx context.Context, workspace string) (*mockLibraryState, error) {
	root, err := n.mockRoot(ctx, workspace)
	if err != nil {
		return nil, err
	}
	state, err := readMockLibrary(root)
	if err != nil {
		return nil, err
	}
	if err := validateMockLibrary(ctx, state); err != nil {
		return nil, err
	}
	return state, nil
}

// CompileScene compiles the selected responses of the workspace's current
// scene into proxy rules. workspaceRoot contains vilox.config.ts, cases/ and mocks/.
func CompileScene(workspaceRoot string) ([]Rule, error) {
	return PreviewRunScene(context.Background(), workspaceRoot, "")
}

func selectedRunScene(ctx context.Context, root, name string) (*mockLibraryState, *contracts.MockScene, error) {
	state, err := readMockLibrary(filepath.Join(root, "mocks"))
	if err != nil {
		return nil, nil, err
	}
	if err := validateMockLibrary(ctx, state); err != nil {
		return nil, nil, err
	}
	var chosen *contracts.MockScene
	for i := range state.Library.Scenes {
		scene := &state.Library.Scenes[i]
		if name == "" {
			if scene.SceneID != state.Library.ActiveSceneID {
				continue
			}
		} else if scene.SceneID != name && scene.Name != name {
			continue
		}
		if chosen != nil {
			return nil, nil, errors.New("MOCK_SCENE_AMBIGUOUS")
		}
		chosen = scene
	}
	if chosen == nil {
		return nil, nil, errors.New("MOCK_SCENE_NOT_FOUND")
	}
	return state, chosen, nil
}

// PreviewRunScene compiles the same selection RunSceneInputs would freeze
// without activating it in the workspace.
func PreviewRunScene(ctx context.Context, root, name string) ([]Rule, error) {
	preview, err := InspectRunScene(ctx, root, name)
	return preview.Rules, err
}

// ScenePreview retains the provenance of the actual rules installed by the
// proxy. Paused rules and other responses can still be used by named mocks.
type ScenePreview struct {
	Rules   []Rule
	Sources map[string]SceneSource
}

type SceneSource struct {
	Path       string
	ResponseID string
}

func InspectRunScene(ctx context.Context, root, name string) (ScenePreview, error) {
	state, scene, err := selectedRunScene(ctx, root, name)
	if err != nil {
		return ScenePreview{}, err
	}
	rules, err := compileMockScene(ctx, state.Library, scene.Selections)
	if err != nil {
		return ScenePreview{}, err
	}
	preview := ScenePreview{Rules: rules, Sources: make(map[string]SceneSource, len(rules))}
	for _, rule := range rules {
		relative, err := filepath.Rel(root, state.RuleFiles[rule.ID])
		if err != nil {
			return ScenePreview{}, err
		}
		preview.Sources[rule.ID] = SceneSource{Path: filepath.ToSlash(relative), ResponseID: scene.Selections[rule.ID].(string)}
	}
	return preview, nil
}

// RunSceneInputs freezes just the selected scene and its referenced rules.
// CompileScene reads the staged copy, so a later change to the live workspace
// cannot alter this run or its reproductions.
func RunSceneInputs(ctx context.Context, root, name string) (map[string][]byte, error) {
	state, chosen, err := selectedRunScene(ctx, root, name)
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte)
	if len(chosen.Selections) == 0 && name == "" {
		return files, nil
	}
	raw, err := json.Marshal(mockScenesDocument{Scenes: []contracts.MockScene{*chosen}, ActiveSceneID: chosen.SceneID})
	if err != nil {
		return nil, err
	}
	files["mocks/"+mockScenesFileName] = raw
	for _, rule := range state.Library.Rules {
		if _, selected := chosen.Selections[rule.RuleID]; !selected {
			continue
		}
		relative, err := filepath.Rel(root, state.RuleFiles[rule.RuleID])
		if err != nil {
			return nil, err
		}
		rule.Hash = ""
		raw, err := json.Marshal(rule)
		if err != nil {
			return nil, err
		}
		files[filepath.ToSlash(relative)] = raw
	}
	return files, nil
}

// CompileNamed compiles rules selected by rule and response name for one
// running case. It does not consult the workspace's current scene.
func CompileNamed(workspaceRoot string, selections []contracts.MockSelection) ([]Rule, error) {
	state, err := readMockLibrary(filepath.Join(workspaceRoot, "mocks"))
	if err != nil {
		return nil, err
	}
	if err := validateMockLibrary(context.Background(), state); err != nil {
		return nil, err
	}
	rules := make([]Rule, 0, len(selections))
	for _, selection := range selections {
		var rule *contracts.MockRule
		for index := range state.Library.Rules {
			if state.Library.Rules[index].Name != selection.RuleName {
				continue
			}
			if rule != nil {
				return nil, fmt.Errorf("MOCK_RULE_NAME_AMBIGUOUS: %s", selection.RuleName)
			}
			rule = &state.Library.Rules[index]
		}
		if rule == nil {
			return nil, fmt.Errorf("MOCK_RULE_NOT_FOUND: %s", selection.RuleName)
		}
		var response *contracts.MockResponse
		for index := range rule.Responses {
			if rule.Responses[index].Name != selection.ResponseName {
				continue
			}
			if response != nil {
				return nil, fmt.Errorf("MOCK_RESPONSE_NAME_AMBIGUOUS: %s/%s", selection.RuleName, selection.ResponseName)
			}
			response = &rule.Responses[index]
		}
		if response == nil {
			return nil, fmt.Errorf("MOCK_RESPONSE_NOT_FOUND: %s/%s", selection.RuleName, selection.ResponseName)
		}
		compiled, err := compileMockResponse(context.Background(), rule.Match, *response)
		if err != nil {
			return nil, err
		}
		compiled.ID = rule.RuleID
		rules = append(rules, compiled)
	}
	if err := ValidateRules(context.Background(), rules); err != nil {
		return nil, err
	}
	return rules, nil
}

func (n *Netplane) MockList(ctx context.Context, workspace string) (contracts.MockListResult, error) {
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockListResult{}, err
	}
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockListResult{}, err
	}
	scene, err := activeMockScene(&state.Library)
	if err != nil {
		return contracts.MockListResult{}, err
	}
	addMockHits(n, workspace, &state.Library)
	return contracts.MockListResult{Rules: state.Library.Rules, Scenes: state.Library.Scenes, CurrentScene: scene.Name}, nil
}

func (n *Netplane) MockFromFlow(ctx context.Context, workspace string, flow Flow, patch *contracts.MockFlowPatch) (contracts.MockRuleResult, error) {
	if flow.FlowID == "" {
		return contracts.MockRuleResult{}, errors.New("MOCK_FLOW_REQUIRED")
	}
	if flow.Incomplete || flow.Truncated || flow.Error != "" || flow.Status < 200 {
		return contracts.MockRuleResult{}, errors.New("MOCK_FLOW_BODY_MISMATCH")
	}
	match := mockFlowMatch(flow)
	if match.Host == "" || match.Path == "" {
		return contracts.MockRuleResult{}, errors.New("MOCK_FLOW_URL_INVALID")
	}
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockRuleResult{}, err
	}
	mockWriteMu.Lock()
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		mockWriteMu.Unlock()
		return contracts.MockRuleResult{}, err
	}
	scene, err := activeMockScene(&state.Library)
	if err != nil {
		mockWriteMu.Unlock()
		return contracts.MockRuleResult{}, err
	}
	var target *contracts.MockRule
	for index := range state.Library.Rules {
		if mockMatchKey(state.Library.Rules[index].Match) == mockMatchKey(match) {
			target = &state.Library.Rules[index]
			break
		}
	}
	var response contracts.MockResponse
	if patch != nil {
		response, err = mockPatchResponse(flow, target, patch)
	} else {
		response, err = mockReplaceResponse(flow, target, scene)
	}
	if err != nil {
		mockWriteMu.Unlock()
		return contracts.MockRuleResult{}, err
	}
	if target == nil {
		target = &contracts.MockRule{
			RuleID:    store.ID("mock_rule"),
			Name:      uniqueMockRuleName(state.Library.Rules, mockFlowName(flow.URL)),
			Match:     match,
			Responses: []contracts.MockResponse{response},
		}
		state.Library.Rules = append(state.Library.Rules, *target)
	} else {
		response.Name = uniqueMockResponseName(target.Responses, response.Name)
		target.Responses = append(target.Responses, response)
	}
	scene.Selections[target.RuleID] = response.ResponseID
	if err := validateMockLibrary(ctx, state); err != nil {
		mockWriteMu.Unlock()
		return contracts.MockRuleResult{}, err
	}
	hash, err := n.writeChangedMockRule(state, target)
	if err == nil {
		err = n.writeMockScenes(state)
	}
	result := contracts.MockRuleResult{}
	if err == nil {
		target.Hash = hash
		result.Rule = *target
	}
	mockWriteMu.Unlock()
	if err != nil {
		return contracts.MockRuleResult{}, err
	}
	n.resetMockHits(workspace, state.Library)
	if err := n.ReloadScene(workspace); err != nil {
		return result, err
	}
	return result, nil
}

func (n *Netplane) SaveMockRule(ctx context.Context, workspace, expectedHash string, rule contracts.MockRule) (contracts.MockSaveResult, error) {
	if len(rule.Responses) == 0 {
		return contracts.MockSaveResult{}, errors.New("MOCK_RESPONSE_REQUIRED")
	}
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockSaveResult{}, err
	}
	mockWriteMu.Lock()
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		mockWriteMu.Unlock()
		return contracts.MockSaveResult{}, err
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
	if existing != nil {
		if state.RuleHashes[rule.RuleID] != expectedHash {
			mockWriteMu.Unlock()
			return contracts.MockSaveResult{}, errMockFileChanged
		}
		for index := range state.Library.Rules {
			if state.Library.Rules[index].RuleID == rule.RuleID {
				state.Library.Rules[index] = rule
				break
			}
		}
	} else {
		if expectedHash != "" {
			mockWriteMu.Unlock()
			return contracts.MockSaveResult{}, errMockFileChanged
		}
		state.Library.Rules = append(state.Library.Rules, rule)
	}
	scene, err := activeMockScene(&state.Library)
	if err == nil {
		for index := range state.Library.Scenes {
			normalizeSceneSelection(&state.Library.Scenes[index], rule)
		}
		if existing == nil {
			scene.Selections[rule.RuleID] = rule.Responses[0].ResponseID
		}
		err = validateMockLibrary(ctx, state)
		if err == nil {
			_, err = compileMockScene(ctx, state.Library, scene.Selections)
		}
	}
	var hash string
	if err == nil {
		hash, err = n.writeChangedMockRule(state, &rule)
	}
	if err == nil {
		err = n.writeMockScenes(state)
		if err != nil && existing == nil {
			// The scene rename failed. Undo only this creation before
			// releasing the lock to an independent editor.
			if removeErr := os.Remove(state.RuleFiles[rule.RuleID]); removeErr != nil {
				err = fmt.Errorf("%w: cleanup incomplete: mock %s: %v", err, rule.RuleID, removeErr)
			}
		}
	}
	mockWriteMu.Unlock()
	if err != nil {
		return contracts.MockSaveResult{}, err
	}
	rule.Hash = hash
	n.resetMockHits(workspace, state.Library)
	result := contracts.MockSaveResult{Rule: rule, Hash: hash}
	if err := n.ReloadScene(workspace); err != nil {
		return result, err
	}
	return result, nil
}

func (n *Netplane) DeleteMockRule(ctx context.Context, workspace, ruleID, expectedHash string) (contracts.MockAck, error) {
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockAck{}, err
	}
	mockWriteMu.Lock()
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		mockWriteMu.Unlock()
		return contracts.MockAck{}, err
	}
	index := -1
	for candidate := range state.Library.Rules {
		if state.Library.Rules[candidate].RuleID == ruleID {
			index = candidate
			break
		}
	}
	if index < 0 {
		mockWriteMu.Unlock()
		return contracts.MockAck{}, errors.New("NOT_FOUND")
	}
	if expectedHash != "" && state.RuleHashes[ruleID] != expectedHash {
		mockWriteMu.Unlock()
		return contracts.MockAck{}, errMockFileChanged
	}
	filePath := state.RuleFiles[ruleID]
	state.Library.Rules = append(state.Library.Rules[:index], state.Library.Rules[index+1:]...)
	for sceneIndex := range state.Library.Scenes {
		delete(state.Library.Scenes[sceneIndex].Selections, ruleID)
	}
	if err := validateMockLibrary(ctx, state); err != nil {
		mockWriteMu.Unlock()
		return contracts.MockAck{}, err
	}
	if err := n.writeMockScenes(state); err != nil {
		mockWriteMu.Unlock()
		return contracts.MockAck{}, err
	}
	if err := os.Remove(filePath); err != nil {
		mockWriteMu.Unlock()
		return contracts.MockAck{}, err
	}
	mockWriteMu.Unlock()
	n.resetMockHits(workspace, state.Library)
	if err := n.ReloadScene(workspace); err != nil {
		return contracts.MockAck{}, err
	}
	return contracts.MockAck{Ok: true}, nil
}

func (n *Netplane) SelectMockResponse(ctx context.Context, workspace, ruleID string, responseID *string) (contracts.MockScene, error) {
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockScene{}, err
	}
	mockWriteMu.Lock()
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, err
	}
	rule := findMockRule(state.Library.Rules, ruleID)
	if rule == nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, errors.New("NOT_FOUND")
	}
	if responseID != nil && findMockResponse(rule.Responses, *responseID) == nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, errors.New("NOT_FOUND")
	}
	scene, err := activeMockScene(&state.Library)
	if err == nil {
		if responseID == nil {
			scene.Selections[ruleID] = nil
		} else {
			scene.Selections[ruleID] = *responseID
		}
		err = validateMockLibrary(ctx, state)
	}
	if err == nil {
		err = n.writeMockScenes(state)
	}
	var result contracts.MockScene
	if err == nil {
		result = *scene
	}
	mockWriteMu.Unlock()
	if err != nil {
		return contracts.MockScene{}, err
	}
	n.resetMockHits(workspace, state.Library)
	if err := n.ReloadScene(workspace); err != nil {
		return result, err
	}
	return result, nil
}

func (n *Netplane) SaveMockScene(ctx context.Context, workspace, name string) (contracts.MockScene, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return contracts.MockScene{}, errors.New("MOCK_SCENE_NAME_REQUIRED")
	}
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockScene{}, err
	}
	mockWriteMu.Lock()
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, err
	}
	current, err := activeMockScene(&state.Library)
	if err != nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, err
	}
	selections := cloneMockSelections(current.Selections)
	var scene *contracts.MockScene
	for index := range state.Library.Scenes {
		if state.Library.Scenes[index].Name == name {
			scene = &state.Library.Scenes[index]
			scene.Selections = selections
			break
		}
	}
	if scene == nil {
		created := contracts.MockScene{SceneID: store.ID("mock_scene"), Name: name, Selections: selections}
		state.Library.Scenes = append(state.Library.Scenes, created)
		scene = &state.Library.Scenes[len(state.Library.Scenes)-1]
	}
	if err := validateMockLibrary(ctx, state); err != nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, err
	}
	if err := n.writeMockScenes(state); err != nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, err
	}
	result := *scene
	mockWriteMu.Unlock()
	if err := n.ReloadScene(workspace); err != nil {
		return result, err
	}
	return result, nil
}

func (n *Netplane) ActivateMockScene(ctx context.Context, workspace, name string) (contracts.MockScene, error) {
	name = strings.TrimSpace(name)
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockScene{}, err
	}
	mockWriteMu.Lock()
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, err
	}
	var scene *contracts.MockScene
	for index := range state.Library.Scenes {
		if state.Library.Scenes[index].Name == name {
			scene = &state.Library.Scenes[index]
			break
		}
	}
	if scene == nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, errors.New("NOT_FOUND")
	}
	state.Library.ActiveSceneID = scene.SceneID
	if err := validateMockLibrary(ctx, state); err != nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, err
	}
	if err := n.writeMockScenes(state); err != nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, err
	}
	result := *scene
	mockWriteMu.Unlock()
	n.resetMockHits(workspace, state.Library)
	if err := n.ReloadScene(workspace); err != nil {
		return result, err
	}
	return result, nil
}

func (n *Netplane) DeleteMockScene(ctx context.Context, workspace, name string) (contracts.MockScene, error) {
	if err := n.ensureMockWatcher(ctx, workspace); err != nil {
		return contracts.MockScene{}, err
	}
	mockWriteMu.Lock()
	state, err := n.loadMockLibrary(ctx, workspace)
	if err != nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, err
	}
	index := -1
	for candidate := range state.Library.Scenes {
		if state.Library.Scenes[candidate].Name == name {
			index = candidate
			break
		}
	}
	if index < 0 {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, errors.New("NOT_FOUND")
	}
	if len(state.Library.Scenes) == 1 {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, errors.New("MOCK_SCENE_REQUIRED")
	}
	removed := state.Library.Scenes[index]
	state.Library.Scenes = append(state.Library.Scenes[:index], state.Library.Scenes[index+1:]...)
	if state.Library.ActiveSceneID == removed.SceneID {
		state.Library.ActiveSceneID = state.Library.Scenes[0].SceneID
	}
	if err := validateMockLibrary(ctx, state); err != nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, err
	}
	if err := n.writeMockScenes(state); err != nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, err
	}
	scene, err := activeMockScene(&state.Library)
	if err != nil {
		mockWriteMu.Unlock()
		return contracts.MockScene{}, err
	}
	result := *scene
	mockWriteMu.Unlock()
	n.resetMockHits(workspace, state.Library)
	if err := n.ReloadScene(workspace); err != nil {
		return result, err
	}
	return result, nil
}

func (n *Netplane) writeChangedMockRule(state *mockLibraryState, rule *contracts.MockRule) (string, error) {
	root := filepath.Dir(state.ScenesPath)
	rulePath, err := mockRulePath(root, *rule)
	if err != nil {
		return "", err
	}
	oldPath := state.RuleFiles[rule.RuleID]
	state.RuleFiles[rule.RuleID] = rulePath
	hash, err := writeMockRuleFile(rulePath, *rule)
	if err != nil {
		return "", err
	}
	state.RuleHashes[rule.RuleID] = hash
	if oldPath != "" && filepath.Clean(oldPath) != filepath.Clean(rulePath) {
		if err := os.Remove(oldPath); err != nil {
			return "", err
		}
	}
	return hash, nil
}

func (n *Netplane) writeMockScenes(state *mockLibraryState) error {
	document := mockScenesDocument{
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
	return nil
}

func writeMockRuleFile(filePath string, rule contracts.MockRule) (string, error) {
	rule.Hash, rule.Hits = "", 0
	normalizeMockRule(&rule)
	raw, err := json.MarshalIndent(rule, "", "  ")
	if err != nil {
		return "", err
	}
	raw = append(raw, '\n')
	if err := writeMockFile(filePath, raw); err != nil {
		return "", err
	}
	return digest.Hash(raw), nil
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

func normalizeSceneSelection(scene *contracts.MockScene, rule contracts.MockRule) {
	raw, exists := scene.Selections[rule.RuleID]
	if !exists || raw == nil {
		return
	}
	responseID, ok := raw.(string)
	if !ok || findMockResponse(rule.Responses, responseID) == nil {
		delete(scene.Selections, rule.RuleID)
	}
}

func cloneMockSelections(source map[string]any) map[string]any {
	result := make(map[string]any, len(source))
	for ruleID, selection := range source {
		result[ruleID] = selection
	}
	return result
}

func validateMockLibrary(ctx context.Context, state *mockLibraryState) error {
	if len(state.Library.Rules) > 1000 || len(state.Library.Scenes) > 1000 {
		return errors.New("INVALID_MOCK_LIBRARY: too many rules or scenes")
	}
	for _, rule := range state.Library.Rules {
		if err := contracts.Validate("MockRule", rule); err != nil {
			return fmt.Errorf("INVALID_MOCK_LIBRARY: %w", err)
		}
	}
	for _, scene := range state.Library.Scenes {
		if err := contracts.Validate("MockScene", scene); err != nil {
			return fmt.Errorf("INVALID_MOCK_LIBRARY: %w", err)
		}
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
	sceneNames := map[string]bool{}
	for sceneIndex, scene := range state.Library.Scenes {
		if scene.SceneID == "" || sceneIDs[scene.SceneID] {
			return fmt.Errorf("MOCK_SCENE_DUPLICATE_ID: scenes[%d]", sceneIndex)
		}
		if scene.Name == "" || sceneNames[scene.Name] {
			return fmt.Errorf("MOCK_SCENE_DUPLICATE_NAME: scenes[%d]", sceneIndex)
		}
		sceneIDs[scene.SceneID] = true
		sceneNames[scene.Name] = true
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
			return validateJSONPatchRule(rule)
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
				if _, err = schemas.PatchMessage(response.MessageType, nil, response.Patches[:index+1]); err != nil {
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

func compileMockScene(ctx context.Context, library contracts.MockLibrary, selections map[string]any) ([]Rule, error) {
	known := map[string]bool{}
	rules := []Rule{}
	for _, mockRule := range library.Rules {
		raw, selected := selections[mockRule.RuleID]
		if !selected {
			continue
		}
		known[mockRule.RuleID] = true
		if raw == nil {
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
	for ruleID := range selections {
		if !known[ruleID] {
			return nil, fmt.Errorf("MOCK_SCENE_SELECTION_INVALID: %s", ruleID)
		}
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
			if response.SchemaRef == "" {
				return Rule{}, errors.New("MOCK_RESPONSE_SCHEMA_REQUIRED")
			}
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
		if host := parsed.Hostname(); host != "" {
			return host
		}
		return "index"
	}
	return raw
}

func mockFieldName(tokens []string) string {
	if len(tokens) == 0 {
		return "patch"
	}
	return tokens[len(tokens)-1]
}

func mockFlowMatch(flow Flow) contracts.MockMatch {
	parsed, err := url.Parse(flow.URL)
	if err != nil {
		return contracts.MockMatch{}
	}
	return contracts.MockMatch{Method: strings.ToUpper(flow.Method), Host: parsed.Hostname(), Path: parsed.Path}
}

func uniqueMockRuleName(rules []contracts.MockRule, base string) string {
	names := map[string]bool{}
	for _, rule := range rules {
		names[rule.Name] = true
	}
	if !names[base] {
		return base
	}
	for suffix := 2; ; suffix++ {
		candidate := fmt.Sprintf("%s-%d", base, suffix)
		if !names[candidate] {
			return candidate
		}
	}
}

func uniqueMockResponseName(responses []contracts.MockResponse, base string) string {
	names := map[string]bool{}
	for _, response := range responses {
		names[response.Name] = true
	}
	if !names[base] {
		return base
	}
	for suffix := 2; ; suffix++ {
		candidate := fmt.Sprintf("%s-%d", base, suffix)
		if !names[candidate] {
			return candidate
		}
	}
}

func mockReplaceResponse(flow Flow, rule *contracts.MockRule, scene *contracts.MockScene) (contracts.MockResponse, error) {
	body, err := mockFlowBody(flow)
	if err != nil {
		return contracts.MockResponse{}, err
	}
	headers := mockFlowHeaders(flow.ResponseHeaders)
	contentType := firstHeaderValue(headers, "Content-Type")
	grpc := grpcMediaType(contentType)
	response := contracts.MockResponse{
		Kind:       "replace",
		ResponseID: store.ID("mock_response"),
		Name:       mockFlowName(flow.URL),
		Status:     flow.Status,
		Headers:    mockResponseHeaders(headers),
	}
	decoded := body
	if grpc {
		if payload, decodeErr := DecodeUnary(body, firstHeaderValue(headers, "Grpc-Encoding")); decodeErr == nil {
			decoded = payload
		}
	}
	schemaResponse := mockFlowSchemaResponse(rule, scene)
	encoded := false
	if (grpc || protobufMediaType(contentType)) && schemaResponse != nil {
		schemas, loadErr := LoadProto(context.Background(), nil, nil, schemaResponse.SchemaRef)
		if loadErr == nil {
			if jsonBody, encodeErr := schemas.ToJSON(schemaResponse.MessageType, decoded); encodeErr == nil {
				response.Body = string(jsonBody)
				response.BodyKind = "protobuf"
				response.MessageType = schemaResponse.MessageType
				response.SchemaRef = schemaResponse.SchemaRef
				encoded = true
			}
		}
	}
	if !encoded {
		switch {
		case (contentType == "" || jsonMediaType(contentType)) && (len(decoded) == 0 || json.Valid(decoded)):
			response.BodyKind = "json"
			response.Body = string(decoded)
		case strings.HasPrefix(strings.ToLower(contentType), "text/") && utf8.Valid(decoded):
			response.BodyKind = "text"
			response.Body = string(decoded)
		default:
			response.BodyKind = "binaryBase64"
			response.Body = base64.StdEncoding.EncodeToString(body)
		}
	}
	if grpc {
		metadata := map[string][]string{}
		for name, value := range flow.ResponseHeaders {
			metadata[name] = []string{value}
		}
		for name, value := range flow.ResponseTrailers {
			metadata[name] = []string{value}
		}
		response.GrpcStatus, err = mockGRPCStatus(firstHeaderValue(metadata, "Grpc-Status"))
		if err != nil {
			return contracts.MockResponse{}, err
		}
		response.Trailers = map[string][]string{"grpc-status": []string{strconv.FormatInt(response.GrpcStatus, 10)}}
		for _, name := range []string{"grpc-status", "grpc-message", "grpc-status-details-bin"} {
			for key, values := range metadata {
				if strings.EqualFold(key, name) {
					response.Trailers[strings.ToLower(name)] = append([]string{}, values...)
				}
			}
		}
		for key := range response.Headers {
			switch strings.ToLower(key) {
			case "grpc-status", "grpc-message", "grpc-status-details-bin":
				delete(response.Headers, key)
			}
		}
	}
	return response, nil
}

func mockPatchResponse(flow Flow, rule *contracts.MockRule, patch *contracts.MockFlowPatch) (contracts.MockResponse, error) {
	tokens, err := pointerTokens(patch.FieldPath)
	if err != nil || len(tokens) == 0 {
		return contracts.MockResponse{}, errors.New("MOCK_FIELD_PATH_INVALID")
	}
	if _, err := strictJSON(patch.Value); err != nil {
		return contracts.MockResponse{}, errors.New("MOCK_FIELD_VALUE_INVALID")
	}
	headers := mockFlowHeaders(flow.ResponseHeaders)
	contentType := firstHeaderValue(headers, "Content-Type")
	grpc := grpcMediaType(contentType)
	response := contracts.MockResponse{
		Kind:       "patch",
		ResponseID: store.ID("mock_response"),
		Name:       mockFieldName(tokens),
	}
	if grpc || protobufMediaType(contentType) {
		if rule == nil {
			return contracts.MockResponse{}, errors.New("MOCK_RESPONSE_SCHEMA_REQUIRED")
		}
		schemaResponse := mockFlowSchemaResponse(rule, nil)
		if schemaResponse == nil {
			return contracts.MockResponse{}, errors.New("MOCK_RESPONSE_SCHEMA_REQUIRED")
		}
		response.MessageType = schemaResponse.MessageType
		response.SchemaRef = schemaResponse.SchemaRef
		response.Grpc = grpc
		response.Patches = []contracts.ProtoPatch{{Path: tokens, Op: "set", Value: patch.Value}}
		return response, nil
	}
	response.JsonPatches = []contracts.JSONPatchOperation{{Op: "replace", Path: patch.FieldPath, Value: patch.Value}}
	return response, nil
}

func mockFlowBody(flow Flow) ([]byte, error) {
	if flow.ResponseBodyBase64 {
		return base64.StdEncoding.DecodeString(flow.ResponseBody)
	}
	return []byte(flow.ResponseBody), nil
}

func mockFlowHeaders(headers map[string]string) map[string][]string {
	result := make(map[string][]string, len(headers))
	for name, value := range headers {
		result[name] = []string{value}
	}
	return result
}

func mockFlowSchemaResponse(rule *contracts.MockRule, scene *contracts.MockScene) *contracts.MockResponse {
	if rule == nil {
		return nil
	}
	if scene != nil {
		if raw, ok := scene.Selections[rule.RuleID]; ok {
			if responseID, valid := raw.(string); valid {
				if response := findMockResponse(rule.Responses, responseID); response != nil && response.BodyKind == "protobuf" {
					return response
				}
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

func mockGRPCStatus(value string) (int64, error) {
	if value == "" {
		return 0, nil
	}
	status, err := strconv.ParseInt(value, 10, 64)
	if err != nil || status < 0 || status > 16 || strconv.FormatInt(status, 10) != value {
		return 0, errors.New("MOCK_FLOW_GRPC_STATUS_INVALID")
	}
	return status, nil
}
