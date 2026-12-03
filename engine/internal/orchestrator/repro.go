package orchestrator

import (
	"archive/zip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

const (
	reproScenePrefix = "复现-"
)

type reproRecording struct {
	WorkspaceID string                            `json:"workspaceId"`
	RecordingID string                            `json:"recordingId"`
	AttemptID   string                            `json:"attemptId"`
	State       string                            `json:"state"`
	Replay      *contracts.NetworkRecordingReplay `json:"replay,omitempty"`
}

type reproScenesDocument struct {
	Scenes        []contracts.MockScene `json:"scenes"`
	ActiveSceneID string                `json:"activeSceneId"`
}

// ExportRepro writes one sealed attempt as a self-contained reproduction zip.
// The package contains no screenshots or recordings; replay traffic is reduced
// to the recorded Mock scene so a developer can restart only the necessary state.
func (o *Orchestrator) ExportRepro(ctx context.Context, workspace, runID, attemptID string) (contracts.ReproExportResult, error) {
	if runID == "" || attemptID == "" {
		return contracts.ReproExportResult{}, errors.New("REPRO_RUN_AND_ATTEMPT_REQUIRED")
	}
	w, err := o.workspaceRecord(ctx, workspace)
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	report, err := o.Report(ctx, workspace, runID)
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	encoded, _ := report["sealedPayloadBase64"].(string)
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return contracts.ReproExportResult{}, errors.New("REPRO_SEALED_PAYLOAD_INVALID")
	}
	var frozen contracts.RunReport
	if err = contracts.DecodeJSON(payload, &frozen); err != nil {
		return contracts.ReproExportResult{}, err
	}
	var payloadValue map[string]any
	if err = contracts.DecodeJSON(payload, &payloadValue); err != nil {
		return contracts.ReproExportResult{}, err
	}
	var attempt *contracts.Attempt
	for index := range frozen.Attempts {
		if frozen.Attempts[index].AttemptID == attemptID && frozen.Attempts[index].RunID == runID {
			attempt = &frozen.Attempts[index]
			break
		}
	}
	if attempt == nil || attempt.SealedAt == "" {
		return contracts.ReproExportResult{}, errors.New("REPRO_SEALED_ATTEMPT_REQUIRED")
	}
	var definition workersup.Definition
	if _, err = o.Store.GetInWorkspace(ctx, "definition", attempt.DefinitionHash, workspace, &definition); err != nil {
		return contracts.ReproExportResult{}, err
	}
	if definition.WorkspaceID != workspace {
		return contracts.ReproExportResult{}, errors.New("REPRO_DEFINITION_IDENTITY_MISMATCH")
	}
	snapshotRaw, err := os.ReadFile(definition.SnapshotPath)
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	snapshot, err := workersup.VerifySnapshot(snapshotRaw)
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	test := reproManifestTest(snapshot.Manifest, attempt.TestID)
	if test.TestID == "" {
		return contracts.ReproExportResult{}, errors.New("REPRO_CASE_SOURCE_UNAVAILABLE")
	}
	sources, err := reproCaseSources(snapshot, test.File)
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	device, err := reproAttemptDevice(frozen, *attempt)
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	appID := frozenApp(definition, device.Platform, device.Kind)
	if appID == "" {
		for _, receipt := range frozen.AppReceipts {
			if receipt.AttemptID == attempt.AttemptID && receipt.TargetAppID != "" {
				appID = receipt.TargetAppID
				break
			}
		}
	}
	sceneName := reproSceneName(runID)
	referenced, err := o.reproReferencedMocks(ctx, workspace, attempt)
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	recorded, err := o.reproRecordedMocks(ctx, workspace, attempt, sceneName)
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	mockLibrary := mergeReproMocksForExport(referenced, recorded, sceneName)
	document := contracts.ReproDocument{
		RunID:                       runID,
		AttemptID:                   attemptID,
		TestID:                      attempt.TestID,
		Title:                       test.Title,
		Platform:                    device.Platform,
		DeviceModel:                 device.Model,
		AppID:                       appID,
		AppVersion:                  "",
		NetworkEnvironmentSelection: w.NetworkEnvironmentSelection,
		DescriptorCommits:           reproDescriptorCommits(payloadValue),
		Attempt:                     *attempt,
	}
	if document.Title == "" {
		for _, result := range frozen.Matrix {
			if result.TestID == attempt.TestID && result.DeviceID == attempt.DeviceID {
				document.Title = result.Title
				break
			}
		}
	}
	if document.Title == "" {
		document.Title = attempt.TestID
	}
	if err = contracts.Validate("ReproDocument", document); err != nil {
		return contracts.ReproExportResult{}, err
	}
	documentJSON, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	documentJSON = append(documentJSON, '\n')
	brief, err := renderBrief(frozen, attempt, report["manifestHash"].(string), "sealed.json", o.Store.Root)
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	files := map[string][]byte{
		"repro.json": documentJSON,
		"brief.md":   []byte(brief),
	}
	for name, body := range sources {
		files["case/"+name] = body
	}
	mockFiles, err := reproMockFiles(mockLibrary)
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	for name, body := range mockFiles {
		files["mocks/"+name] = body
	}
	root, err := filepath.EvalSymlinks(w.Root)
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	directory, err := reproWorkspaceDirectory(root, ".vilox", "repro")
	if err != nil {
		return contracts.ReproExportResult{}, err
	}
	archivePath := filepath.Join(directory, reproArchiveName(document.Title, runID))
	if err = writeReproArchive(archivePath, files); err != nil {
		return contracts.ReproExportResult{}, err
	}
	return contracts.ReproExportResult{Path: archivePath}, nil
}

// ImportRepro extracts case sources under repro/<run prefix>/ and merges the
// package Mock rules and scene into the workspace library. It never activates
// the imported scene or applies the recorded environment.
func (o *Orchestrator) ImportRepro(ctx context.Context, workspace, archivePath string) (contracts.ReproImportResult, error) {
	if archivePath == "" {
		return contracts.ReproImportResult{}, errors.New("REPRO_ARCHIVE_REQUIRED")
	}
	w, err := o.workspaceRecord(ctx, workspace)
	if err != nil {
		return contracts.ReproImportResult{}, err
	}
	root, err := filepath.EvalSymlinks(w.Root)
	if err != nil {
		return contracts.ReproImportResult{}, err
	}
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		return contracts.ReproImportResult{}, err
	}
	defer archive.Close()
	var document contracts.ReproDocument
	var documentRaw, brief []byte
	foundDocument := false
	for _, file := range archive.File {
		switch file.Name {
		case "repro.json":
			documentRaw, err = reproZipBytes(file)
			if err == nil {
				err = contracts.DecodeJSON(documentRaw, &document)
			}
			foundDocument = err == nil
		case "brief.md":
			brief, err = reproZipBytes(file)
		}
		if err != nil {
			return contracts.ReproImportResult{}, err
		}
	}
	if !foundDocument {
		return contracts.ReproImportResult{}, errors.New("REPRO_DOCUMENT_REQUIRED")
	}
	if err = contracts.Validate("ReproDocument", document); err != nil {
		return contracts.ReproImportResult{}, err
	}
	prefix := reproRunPrefix(document.RunID)
	if prefix == "" {
		return contracts.ReproImportResult{}, errors.New("REPRO_RUN_ID_REQUIRED")
	}
	_, err = reproWorkspaceDirectory(root, "repro", prefix)
	if err != nil {
		return contracts.ReproImportResult{}, err
	}
	for _, file := range archive.File {
		if file.FileInfo().IsDir() {
			continue
		}
		switch {
		case strings.HasPrefix(file.Name, "case/"):
			relative, safeErr := reproSafeArchivePath(strings.TrimPrefix(file.Name, "case/"))
			if safeErr != nil {
				return contracts.ReproImportResult{}, safeErr
			}
			body, readErr := reproZipBytes(file)
			if readErr != nil {
				return contracts.ReproImportResult{}, readErr
			}
			if err = reproWriteWorkspaceFile(root, filepath.Join("repro", prefix, filepath.FromSlash(relative)), body); err != nil {
				return contracts.ReproImportResult{}, err
			}
		case file.Name == "repro.json":
			if err = reproWriteWorkspaceFile(root, filepath.Join("repro", prefix, "repro.json"), documentRaw); err != nil {
				return contracts.ReproImportResult{}, err
			}
		case file.Name == "brief.md":
			if err = reproWriteWorkspaceFile(root, filepath.Join("repro", prefix, "brief.md"), brief); err != nil {
				return contracts.ReproImportResult{}, err
			}
		}
	}
	mockLibrary, hasMocks, err := reproMocksFromArchive(archive)
	if err != nil {
		return contracts.ReproImportResult{}, err
	}
	sceneID := ""
	if hasMocks {
		_, sceneID, err = o.mergeReproMocks(ctx, workspace, mockLibrary, reproSceneName(document.RunID))
		if err != nil {
			return contracts.ReproImportResult{}, err
		}
	}
	caseIDs := []string{}
	if document.TestID != "" {
		caseIDs = append(caseIDs, document.TestID)
	}
	return contracts.ReproImportResult{CaseIDs: caseIDs, SceneID: sceneID, EnvironmentSelection: document.NetworkEnvironmentSelection, Attempt: document.Attempt}, nil
}

func reproManifestTest(manifest []workersup.ManifestTest, testID string) workersup.ManifestTest {
	for _, test := range manifest {
		if test.TestID == testID {
			return test
		}
	}
	return workersup.ManifestTest{}
}

func reproAttemptDevice(report contracts.RunReport, attempt contracts.Attempt) (contracts.Device, error) {
	for _, snapshot := range report.DeviceSnapshots {
		if snapshot.Phase == "attempt_start" && snapshot.AttemptID == attempt.AttemptID && snapshot.Device.DeviceID == attempt.DeviceID {
			return snapshot.Device, nil
		}
	}
	for _, snapshot := range report.DeviceSnapshots {
		if snapshot.Phase == "selection" && snapshot.Device.DeviceID == attempt.DeviceID {
			return snapshot.Device, nil
		}
	}
	for _, device := range report.Devices {
		if device.DeviceID == attempt.DeviceID {
			return device, nil
		}
	}
	return contracts.Device{}, errors.New("REPRO_DEVICE_FACTS_UNAVAILABLE")
}

func reproDescriptorCommits(payload map[string]any) map[string]string {
	result := map[string]string{}
	run, _ := payload["run"].(map[string]any)
	raw, exists := run["descriptorCommits"]
	if !exists {
		return result
	}
	encoded, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(encoded, &result) != nil {
		return map[string]string{}
	}
	if result == nil {
		return map[string]string{}
	}
	return result
}

var reproImportPattern = regexp.MustCompile(`(?:\bfrom\s+|\bimport\s+|\brequire\s*\(\s*|\bimport\s*\(\s*)["']([^"']+)["']`)

func reproCaseSources(snapshot workersup.Snapshot, entry string) (map[string][]byte, error) {
	if entry == "" {
		return nil, errors.New("REPRO_CASE_SOURCE_UNAVAILABLE")
	}
	files := map[string][]byte{}
	var visit func(string) error
	visit = func(name string) error {
		name = path.Clean(filepath.ToSlash(name))
		if _, exists := files[name]; exists {
			return nil
		}
		encoded, exists := snapshot.SourceFiles[name]
		if !exists {
			return fmt.Errorf("REPRO_CASE_SOURCE_MISSING: %s", name)
		}
		body, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil || workersup.Hash(body) != snapshot.SourceGraph[name] {
			return fmt.Errorf("REPRO_CASE_SOURCE_HASH_MISMATCH: %s", name)
		}
		files[name] = body
		for _, match := range reproImportPattern.FindAllSubmatch(body, -1) {
			spec := string(match[1])
			if !strings.HasPrefix(spec, ".") {
				continue
			}
			resolved := reproResolveSource(name, spec, snapshot.SourceGraph)
			if resolved == "" {
				return fmt.Errorf("REPRO_CASE_IMPORT_MISSING: %s: %s", name, spec)
			}
			if err = visit(resolved); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(entry); err != nil {
		return nil, err
	}
	return files, nil
}

func reproResolveSource(from, spec string, graph map[string]string) string {
	base := path.Clean(path.Join(path.Dir(from), spec))
	candidates := []string{
		base,
		base + ".ts",
		base + ".tsx",
		base + ".js",
		base + ".mjs",
		base + ".json",
		path.Join(base, "index.ts"),
		path.Join(base, "index.tsx"),
		path.Join(base, "index.js"),
	}
	for _, candidate := range candidates {
		if _, exists := graph[candidate]; exists {
			return candidate
		}
	}
	return ""
}

func (o *Orchestrator) reproReferencedMocks(ctx context.Context, workspace string, attempt *contracts.Attempt) (contracts.MockLibrary, error) {
	if o.Net == nil {
		return contracts.MockLibrary{}, errors.New("REPRO_MOCK_LIBRARY_UNAVAILABLE")
	}
	library, err := o.Net.MockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibrary{}, err
	}
	result := contracts.MockLibrary{Rules: []contracts.MockRule{}, Scenes: []contracts.MockScene{}}
	seen := map[string]bool{}
	for _, input := range attempt.Inputs {
		if input.Operation != "net.mock" {
			continue
		}
		raw, err := json.Marshal(input.Payload)
		if err != nil {
			return contracts.MockLibrary{}, err
		}
		var params struct {
			Selections []contracts.MockSelection `json:"selections"`
		}
		if err = json.Unmarshal(raw, &params); err != nil {
			return contracts.MockLibrary{}, err
		}
		for _, selection := range params.Selections {
			if seen[selection.RuleName] {
				continue
			}
			seen[selection.RuleName] = true
			rule := reproMockRuleByName(library.Rules, selection.RuleName)
			if rule == nil {
				return contracts.MockLibrary{}, fmt.Errorf("REPRO_MOCK_RULE_NOT_FOUND: %s", selection.RuleName)
			}
			result.Rules = append(result.Rules, cloneReproMockRule(*rule))
		}
	}
	return result, nil
}

func (o *Orchestrator) reproRecordedMocks(ctx context.Context, workspace string, attempt *contracts.Attempt, sceneName string) (contracts.MockLibrary, error) {
	if o.Evidence == nil {
		return contracts.MockLibrary{}, errors.New("REPRO_EVIDENCE_UNAVAILABLE")
	}
	rawRecordings, err := o.Store.List(ctx, "network_recording", workspace)
	if err != nil {
		return contracts.MockLibrary{}, err
	}
	entries := []contracts.NetworkReplayEntry{}
	for _, raw := range rawRecordings {
		var recording reproRecording
		if err = contracts.DecodeJSON(raw, &recording); err != nil {
			return contracts.MockLibrary{}, err
		}
		if recording.AttemptID != attempt.AttemptID || recording.Replay == nil || recording.Replay.Status != "available" || recording.Replay.ArchiveEvidenceID == "" {
			continue
		}
		body, item, release, readErr := o.Evidence.ReadOwned(ctx, recording.Replay.ArchiveEvidenceID, workspace)
		if readErr != nil {
			return contracts.MockLibrary{}, readErr
		}
		if item.Kind != "network_replay_archive" || item.Truncated || item.Hash != recording.Replay.ArchiveHash {
			release()
			return contracts.MockLibrary{}, errors.New("REPRO_REPLAY_ARCHIVE_MISMATCH")
		}
		var replay contracts.NetworkReplayArchive
		decodeErr := contracts.DecodeJSON(body, &replay)
		release()
		if decodeErr != nil {
			return contracts.MockLibrary{}, decodeErr
		}
		entries = append(entries, replay.Entries...)
	}
	return netplane.MockLibraryFromRecording(contracts.NetworkReplayArchive{Version: 1, Entries: entries}, sceneName)
}

func mergeReproMocksForExport(referenced, recorded contracts.MockLibrary, sceneName string) contracts.MockLibrary {
	result := contracts.MockLibrary{Rules: []contracts.MockRule{}, Scenes: []contracts.MockScene{}}
	for _, rule := range referenced.Rules {
		result.Rules = append(result.Rules, cloneReproMockRule(rule))
	}
	ruleMap := map[string]string{}
	responseMap := map[string]map[string]string{}
	for _, incoming := range recorded.Rules {
		index := reproMockRuleIndexByMatch(result.Rules, incoming.Match)
		if index >= 0 {
			ruleMap[incoming.RuleID] = result.Rules[index].RuleID
			responseMap[incoming.RuleID] = appendReproMockResponses(&result.Rules[index], incoming.Responses)
			continue
		}
		rule := cloneReproMockRule(incoming)
		rule.Name = uniqueReproRuleName(rule.Name, rule.Match, result.Rules)
		rule.Responses = []contracts.MockResponse{}
		responseMap[incoming.RuleID] = appendReproMockResponses(&rule, incoming.Responses)
		result.Rules = append(result.Rules, rule)
		ruleMap[incoming.RuleID] = rule.RuleID
	}
	scene := contracts.MockScene{SceneID: store.ID("mock_scene"), Name: sceneName, Selections: map[string]any{}}
	for _, recordedScene := range recorded.Scenes {
		for ruleID, raw := range recordedScene.Selections {
			finalRuleID := ruleMap[ruleID]
			if finalRuleID == "" {
				continue
			}
			if responseID, ok := raw.(string); ok {
				if mapped := responseMap[ruleID][responseID]; mapped != "" {
					raw = mapped
				}
			}
			scene.Selections[finalRuleID] = raw
		}
	}
	result.Scenes = []contracts.MockScene{scene}
	result.ActiveSceneID = scene.SceneID
	return result
}

func reproMockFiles(library contracts.MockLibrary) (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, rule := range library.Rules {
		if rule.Match.Host == "" || rule.Name == "" || strings.ContainsAny(rule.Match.Host+rule.Name, `/\`) {
			return nil, errors.New("REPRO_MOCK_PATH_INVALID")
		}
		rule.Hash, rule.Hits = "", 0
		raw, err := json.MarshalIndent(rule, "", "  ")
		if err != nil {
			return nil, err
		}
		files[path.Join(rule.Match.Host, rule.Name+".mock.json")] = append(raw, '\n')
	}
	scenes := reproScenesDocument{Scenes: library.Scenes, ActiveSceneID: library.ActiveSceneID}
	raw, err := json.MarshalIndent(scenes, "", "  ")
	if err != nil {
		return nil, err
	}
	files["scenes.json"] = append(raw, '\n')
	return files, nil
}

func (o *Orchestrator) mergeReproMocks(ctx context.Context, workspace string, imported contracts.MockLibrary, sceneName string) (contracts.MockLibrary, string, error) {
	if o.Net == nil {
		return contracts.MockLibrary{}, "", errors.New("REPRO_MOCK_LIBRARY_UNAVAILABLE")
	}
	current, err := o.Net.MockLibrary(ctx, workspace)
	if err != nil {
		return contracts.MockLibrary{}, "", err
	}
	ruleMap := map[string]string{}
	responseMap := map[string]map[string]string{}
	for _, incoming := range imported.Rules {
		index := reproMockRuleIndexByMatch(current.Rules, incoming.Match)
		if index >= 0 {
			target := current.Rules[index]
			merged := cloneReproMockRule(target)
			responseMap[incoming.RuleID] = appendReproMockResponses(&merged, incoming.Responses)
			saved, saveErr := o.Net.SaveMockRule(ctx, workspace, target.Hash, merged)
			if saveErr != nil {
				return contracts.MockLibrary{}, "", saveErr
			}
			current = saved.Library
			ruleMap[incoming.RuleID] = target.RuleID
			continue
		}
		rule := cloneReproMockRule(incoming)
		if rule.RuleID == "" || reproMockRuleByID(current.Rules, rule.RuleID) != nil {
			rule.RuleID = store.ID("mock_rule")
		}
		rule.Name = uniqueReproRuleName(rule.Name, rule.Match, current.Rules)
		rule.Responses = []contracts.MockResponse{}
		responseMap[incoming.RuleID] = appendReproMockResponses(&rule, incoming.Responses)
		rule.Hash, rule.Hits = "", 0
		saved, saveErr := o.Net.SaveMockRule(ctx, workspace, "", rule)
		if saveErr != nil {
			return contracts.MockLibrary{}, "", saveErr
		}
		current = saved.Library
		ruleMap[incoming.RuleID] = rule.RuleID
	}
	for _, incoming := range imported.Scenes {
		selections := map[string]any{}
		for ruleID, raw := range incoming.Selections {
			finalRuleID := ruleMap[ruleID]
			if finalRuleID == "" {
				return contracts.MockLibrary{}, "", errors.New("REPRO_MOCK_SELECTION_INVALID")
			}
			if raw == nil {
				selections[finalRuleID] = nil
				continue
			}
			responseID, ok := raw.(string)
			if !ok {
				return contracts.MockLibrary{}, "", errors.New("REPRO_MOCK_SELECTION_INVALID")
			}
			if mapped := responseMap[ruleID][responseID]; mapped != "" {
				responseID = mapped
			}
			selections[finalRuleID] = responseID
		}
		scene := contracts.MockScene{Name: incoming.Name, Selections: selections}
		if existing := reproMockSceneByName(current.Scenes, incoming.Name); existing != nil {
			scene.SceneID = existing.SceneID
		} else {
			scene.SceneID = incoming.SceneID
			if scene.SceneID == "" || reproMockSceneByID(current.Scenes, scene.SceneID) != nil {
				scene.SceneID = store.ID("mock_scene")
			}
		}
		saved, saveErr := o.Net.SaveMockScene(ctx, workspace, current.ScenesHash, scene)
		if saveErr != nil {
			return contracts.MockLibrary{}, "", saveErr
		}
		current = saved.Library
	}
	sceneID := ""
	if scene := reproMockSceneByName(current.Scenes, sceneName); scene != nil {
		sceneID = scene.SceneID
	}
	return current, sceneID, nil
}

func reproMocksFromArchive(archive *zip.ReadCloser) (contracts.MockLibrary, bool, error) {
	rules := []contracts.MockRule{}
	var scenesRaw []byte
	var scenes reproScenesDocument
	found := false
	for _, file := range archive.File {
		if !strings.HasPrefix(file.Name, "mocks/") || file.FileInfo().IsDir() {
			continue
		}
		found = true
		if file.Name == "mocks/scenes.json" {
			raw, err := reproZipBytes(file)
			if err != nil {
				return contracts.MockLibrary{}, false, err
			}
			if err = contracts.DecodeJSON(raw, &scenes); err != nil {
				return contracts.MockLibrary{}, false, err
			}
			scenesRaw = raw
			continue
		}
		if !strings.HasSuffix(file.Name, ".mock.json") {
			continue
		}
		raw, err := reproZipBytes(file)
		if err != nil {
			return contracts.MockLibrary{}, false, err
		}
		var rule contracts.MockRule
		if err = contracts.DecodeJSON(raw, &rule); err != nil {
			return contracts.MockLibrary{}, false, err
		}
		if rule.Name == "" {
			rule.Name = strings.TrimSuffix(path.Base(file.Name), ".mock.json")
		}
		rule.Hash, rule.Hits = "", 0
		rules = append(rules, rule)
	}
	if !found {
		return contracts.MockLibrary{}, false, nil
	}
	if scenesRaw == nil {
		return contracts.MockLibrary{}, false, errors.New("REPRO_MOCK_SCENES_INVALID")
	}
	library := contracts.MockLibrary{Rules: rules, Scenes: scenes.Scenes, ActiveSceneID: scenes.ActiveSceneID, ScenesHash: digest.Hash(scenesRaw)}
	if err := contracts.Validate("MockLibrary", library); err != nil {
		return contracts.MockLibrary{}, false, err
	}
	return library, true, nil
}

func cloneReproMockRule(rule contracts.MockRule) contracts.MockRule {
	raw, _ := json.Marshal(rule)
	var cloned contracts.MockRule
	_ = json.Unmarshal(raw, &cloned)
	return cloned
}

func reproMockRuleByName(rules []contracts.MockRule, name string) *contracts.MockRule {
	for index := range rules {
		if rules[index].Name == name {
			return &rules[index]
		}
	}
	return nil
}

func reproMockRuleByID(rules []contracts.MockRule, id string) *contracts.MockRule {
	for index := range rules {
		if rules[index].RuleID == id {
			return &rules[index]
		}
	}
	return nil
}

func reproMockRuleIndexByMatch(rules []contracts.MockRule, match contracts.MockMatch) int {
	identity := reproMockMatchIdentity(match)
	for index := range rules {
		if reproMockMatchIdentity(rules[index].Match) == identity {
			return index
		}
	}
	return -1
}

func reproMockMatchIdentity(match contracts.MockMatch) string {
	headers := map[string]string{}
	for name, value := range match.HeaderContains {
		headers[strings.ToLower(name)] = value
	}
	canonical := contracts.MockMatch{Method: strings.ToUpper(match.Method), Host: strings.ToLower(match.Host), Path: match.Path, QueryContains: match.QueryContains, HeaderContains: headers}
	raw, _ := json.Marshal(canonical)
	return string(raw)
}

func appendReproMockResponses(rule *contracts.MockRule, incoming []contracts.MockResponse) map[string]string {
	ids := map[string]bool{}
	for _, response := range rule.Responses {
		ids[response.ResponseID] = true
	}
	mapping := map[string]string{}
	for _, response := range incoming {
		response = cloneReproMockResponse(response)
		original := response.ResponseID
		if response.ResponseID == "" || ids[response.ResponseID] {
			response.ResponseID = store.ID("mock_response")
		}
		ids[response.ResponseID] = true
		if original != "" {
			mapping[original] = response.ResponseID
		}
		rule.Responses = append(rule.Responses, response)
	}
	return mapping
}

func cloneReproMockResponse(response contracts.MockResponse) contracts.MockResponse {
	raw, _ := json.Marshal(response)
	var cloned contracts.MockResponse
	_ = json.Unmarshal(raw, &cloned)
	return cloned
}

func uniqueReproRuleName(name string, match contracts.MockMatch, rules []contracts.MockRule) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		if base := path.Base(match.Path); base != "." && base != "/" && base != "" {
			name = base
		} else {
			name = "mock"
		}
	}
	used := map[string]bool{}
	for _, rule := range rules {
		used[strings.ToLower(rule.Match.Host)+"\x00"+rule.Name] = true
	}
	base := name
	for index := 2; used[strings.ToLower(match.Host)+"\x00"+name]; index++ {
		name = base + "-" + strconv.Itoa(index)
	}
	return name
}

func reproMockSceneByName(scenes []contracts.MockScene, name string) *contracts.MockScene {
	for index := range scenes {
		if scenes[index].Name == name {
			return &scenes[index]
		}
	}
	return nil
}

func reproMockSceneByID(scenes []contracts.MockScene, id string) *contracts.MockScene {
	for index := range scenes {
		if scenes[index].SceneID == id {
			return &scenes[index]
		}
	}
	return nil
}

func reproSceneName(runID string) string {
	return reproScenePrefix + reproRunPrefix(runID)
}

func reproRunPrefix(runID string) string {
	if len(runID) > 8 {
		return runID[:8]
	}
	return runID
}

func reproArchiveName(title, runID string) string {
	stem := strings.Map(func(char rune) rune {
		if unicode.IsControl(char) || strings.ContainsRune(`/\:*?"<>|`, char) {
			return '_'
		}
		return char
	}, strings.TrimSpace(title))
	stem = strings.Trim(stem, " .")
	if stem == "" {
		stem = "repro"
	}
	runes := []rune(stem)
	if len(runes) > 80 {
		stem = string(runes[:80])
	}
	return stem + "-" + reproRunPrefix(runID) + ".zip"
}

func reproWorkspaceDirectory(root string, segments ...string) (string, error) {
	current := root
	for _, name := range segments {
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			return "", errors.New("REPRO_PATH_INVALID")
		}
		current = filepath.Join(current, name)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			if err = os.Mkdir(current, 0700); err != nil {
				return "", err
			}
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("REPRO_PATH_ESCAPES_WORKSPACE")
		}
		if !info.IsDir() {
			return "", errors.New("REPRO_PATH_NOT_DIRECTORY")
		}
	}
	return current, nil
}

func reproWriteWorkspaceFile(root, relative string, body []byte) error {
	relative = filepath.Clean(relative)
	if filepath.IsAbs(relative) || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return errors.New("REPRO_CASE_PATH_INVALID")
	}
	directory := filepath.Dir(relative)
	if directory != "." {
		if _, err := reproWorkspaceDirectory(root, strings.Split(directory, string(filepath.Separator))...); err != nil {
			return err
		}
	}
	target := filepath.Join(root, relative)
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return errors.New("REPRO_PATH_ESCAPES_WORKSPACE")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(target), ".repro-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err = temp.Write(body); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	if err = os.Chmod(name, 0600); err != nil {
		return err
	}
	return os.Rename(name, target)
}

func reproSafeArchivePath(name string) (string, error) {
	name = path.Clean(strings.ReplaceAll(name, `\`, "/"))
	if name == "." || name == ".." || path.IsAbs(name) || strings.HasPrefix(name, "../") {
		return "", errors.New("REPRO_CASE_PATH_INVALID")
	}
	return name, nil
}

func reproZipBytes(file *zip.File) ([]byte, error) {
	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

func writeReproArchive(target string, files map[string][]byte) error {
	temp, err := os.CreateTemp(filepath.Dir(target), ".repro-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	archive := zip.NewWriter(temp)
	names := make([]string, 0, len(files))
	for entry := range files {
		names = append(names, entry)
	}
	sort.Strings(names)
	for _, entry := range names {
		header := &zip.FileHeader{Name: entry, Method: zip.Deflate}
		header.SetMode(0600)
		writer, err := archive.CreateHeader(header)
		if err != nil {
			archive.Close()
			temp.Close()
			return err
		}
		if _, err = writer.Write(files[entry]); err != nil {
			archive.Close()
			temp.Close()
			return err
		}
	}
	if err = archive.Close(); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	if err = os.Chmod(name, 0600); err != nil {
		return err
	}
	return os.Rename(name, target)
}
