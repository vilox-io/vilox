package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	"path/filepath"
	"strings"
)

type collectionDraft struct {
	WorkspaceID, Title, Source, SourceKind string
	Inputs                                 map[string]string
	MockScopes                             map[string]any
	Expected                               map[string]any
	UserPath, ContextDigest                string
	ContextRefs                            []ContextDocument
	DocumentRefs                           []string
	BaseCase                               *contracts.CaseDraftBase     `json:"baseCase,omitempty"`
	Iteration                              map[string]any               `json:"iteration,omitempty"`
	ExplorationOrigin                      *contracts.ExplorationOrigin `json:"explorationOrigin,omitempty"`
}

// Only planner-produced drafts carry a context snapshot. Validate its original
// digest without rereading current sources, which may have changed since plan.
func draftCollectionConfig(draft collectionDraft) (map[string]any, error) {
	if draft.DocumentRefs == nil {
		return nil, errors.New("CASE_CONTEXT_DECLARATIONS_REQUIRED")
	}
	config := map[string]any{}
	if draft.MockScopes != nil {
		config["mockScopes"] = draft.MockScopes
	}
	if draft.ContextDigest == "" {
		return config, nil
	}
	if draft.ContextRefs == nil || len(draft.ContextRefs) > maxContextFiles {
		return nil, errors.New("DRAFT_CONTEXT_INVALID")
	}
	seen := map[string]bool{}
	for _, document := range draft.ContextRefs {
		path := filepath.FromSlash(document.Path)
		clean := filepath.Clean(path)
		digest, err := hex.DecodeString(document.SHA256)
		if err != nil || len(digest) != 32 || hex.EncodeToString(digest) != document.SHA256 || document.Path == "" || filepath.IsAbs(path) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || strings.ContainsRune(path, '\x00') || seen[document.Path] || document.Text == "" {
			return nil, errors.New("DRAFT_CONTEXT_INVALID")
		}
		seen[document.Path] = true
	}
	raw, err := json.Marshal(draft.ContextRefs)
	if err != nil || workersup.Hash(raw) != draft.ContextDigest {
		return nil, errors.New("DRAFT_CONTEXT_DIGEST_MISMATCH")
	}
	config["planningContext"] = map[string]any{"contextDigest": draft.ContextDigest, "contextRefs": draft.ContextRefs, "expected": draft.Expected, "userPath": draft.UserPath, "baseCase": draft.BaseCase, "documentRefs": draft.DocumentRefs}
	return config, nil
}

func (o *Orchestrator) TryDraft(ctx context.Context, workspace, caseID string, expectedRevision int64, devices []string, networkSessions map[string]string) (contracts.Run, error) {
	collected, err := o.collectDraftDefinition(ctx, workspace, caseID, expectedRevision)
	if err != nil {
		return contracts.Run{}, err
	}
	return o.startRun(ctx, workspace, collected.definition.DefinitionHash, devices, "draft", false, networkSessions, &runAdmission{draft: &collected})
}

type collectedDraftDefinition struct {
	definition workersup.Definition
	snapshot   map[string]any
	guard      store.Doc
}

// Read and validate the entire exact document before decoding the collection
// projection. Stored metadata and payload identity must not disappear in that
// projection or be repaired by overwriting the embedded revision.
func (o *Orchestrator) readCollectionDraft(ctx context.Context, workspace, caseID string, expectedRevision int64) (collectionDraft, map[string]any, int64, error) {
	if expectedRevision < 1 {
		return collectionDraft{}, nil, 0, errors.New("CASE_DRAFT_REVISION_REQUIRED")
	}
	var snapshot map[string]any
	revision, err := o.Store.GetInWorkspace(ctx, "case_draft", caseID, workspace, &snapshot)
	if err != nil {
		return collectionDraft{}, nil, 0, err
	}
	if revision != expectedRevision {
		return collectionDraft{}, nil, 0, store.ErrConflict
	}
	if err := validateCollectionDraft(snapshot); err != nil {
		return collectionDraft{}, nil, 0, err
	}
	payloadRevision, validRevision := contracts.JSONInteger(snapshot["revision"])
	if snapshot["workspaceId"] != workspace || snapshot["caseId"] != caseID || !validRevision || payloadRevision != revision {
		return collectionDraft{}, nil, 0, errors.New("DRAFT_SNAPSHOT_IDENTITY_MISMATCH")
	}
	if err := o.validateAcceptedDraftReference(ctx, workspace, caseID, snapshot); err != nil {
		return collectionDraft{}, nil, 0, err
	}
	raw, err := json.Marshal(snapshot)
	var draft collectionDraft
	if err != nil || contracts.DecodeJSON(raw, &draft) != nil {
		return collectionDraft{}, nil, 0, errors.New("DRAFT_SNAPSHOT_INVALID")
	}
	return draft, snapshot, revision, nil
}

func (o *Orchestrator) collectDraftDefinition(ctx context.Context, workspace, caseID string, expectedRevision int64) (collectedDraftDefinition, error) {
	draft, snapshot, revision, err := o.readCollectionDraft(ctx, workspace, caseID, expectedRevision)
	if err != nil {
		return collectedDraftDefinition{}, err
	}
	if draft.SourceKind != "flow" {
		return collectedDraftDefinition{}, errors.New("COLLECT_TYPESCRIPT_DRAFT_FROM_ENTRY_MODULE")
	}
	config, e := draftCollectionConfig(draft)
	if e != nil {
		return collectedDraftDefinition{}, e
	}
	definition, e := o.Collect(ctx, workspace, []string{}, config, draft.Source, draft.Inputs)
	if e != nil {
		return collectedDraftDefinition{}, e
	}
	return collectedDraftDefinition{definition: definition, snapshot: snapshot,
		guard: store.Doc{Kind: "case_draft", ID: caseID, Workspace: workspace, Expected: &revision, ReadOnly: true}}, nil
}
func (o *Orchestrator) PlanDraft(ctx context.Context, workspace, goal string, gateway *model.Gateway) (any, error) {
	return o.PlanDraftWithContext(ctx, workspace, goal, nil, nil, "", nil, nil, gateway)
}

// The planner authors the same language compiled by the Worker. Keep the
// example executable in the cross-language planning test, rather than asking
// each caller to supply syntax alongside its business requirements.
const flowPlanningExample = `case: Input submission
requires: {result: ui}
inputs: {value: string, expected: string}
platforms: [android, ios, harmony]
runtimeKinds: [physical, simulator]
recovery: {max: 0, baseline: beforeEach}
setup:
  - terminate
  - launch
steps:
  - scrollIntoView: {selector: {id: input}}
  - type: {id: input, valueFrom: value, replace: true}
  - key: Enter
  - scrollIntoView: {selector: {id: submit}}
  - tap: {id: submit}
  - check: {id: result, ui: {id: output, text: {equalsFrom: expected}}}
cleanup:
  - terminate
`

const flowPlanningReference = `Flow details: scrollIntoView: {selector: <portable selector>, direction: up} brings a target into view through the existing Locator operation; direction is optional and can be up/down/left/right. Use it when a field or button may be offscreen, rather than guessing coordinates or making an AI decision just to scroll. scroll: {selector: <container selector>, direction: up} instead scrolls that container once.
Network rules: exactly one rule is selected per request, by the most specific matching method/host/path, request headers, query and request-body fields; declaration order breaks ties. Rules are alternatives, not a pipeline: a mock response is not subsequently processed by a separate jsonPatch rule. For a fully mocked response, put the final expected JSON directly in the mock body. Use response jsonPatch to modify a real upstream response. Identical matching predicates make the later rule unreachable; represent sequential responses in one rule's state.sequence instead.
UI check: {id: <declared obligation>, ui: {selector: <selector>, text: {equals: <string>}}}; equalsFrom refers to a declared string input. visible or checked is a boolean and must not be combined with text in one check. An empty text expectation requires an actual readable element; absence is not an empty text value.
act: {goal: <string>, decisionSource: model, allowVision: false, until: [{selector: <selector>, condition: visible, expected: true}]}. until uses selector/condition/expected, with condition visible/text/checked. Model actions need business assertions afterwards and cannot certify success themselves.
`

// PlanDraftWithContext is the only model planning path. It receives the
// supplied Mock, user path and explicit requirement document snapshot instead of
// asking the model to guess project context from cwd or hidden files.
func (o *Orchestrator) PlanDraftWithContext(ctx context.Context, workspace, goal string, expected map[string]any, mock map[string]any, userPath string, documentRefs []string, base *contracts.CaseDraftBase, gateway *model.Gateway) (any, error) {
	if goal == "" || len(goal) > 8000 {
		return nil, errors.New("CASE_GOAL_REQUIRED")
	}
	if gateway == nil {
		return nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	var baseline map[string]any
	var previous collectionDraft
	var revision *int64
	caseID := ""
	if base != nil {
		if base.CaseID == "" || base.Revision < 1 {
			return nil, errors.New("CASE_BASE_INVALID")
		}
		var actual int64
		var err error
		previous, baseline, actual, err = o.readCollectionDraft(ctx, workspace, base.CaseID, base.Revision)
		if err != nil {
			return nil, err
		}
		if previous.SourceKind != "flow" {
			return nil, errors.New("CASE_BASE_REQUIRES_FLOW")
		}
		if _, err := draftCollectionConfig(previous); err != nil {
			return nil, err
		}
		if documentRefs == nil {
			documentRefs = append([]string{}, previous.DocumentRefs...)
		}
		caseID, revision = base.CaseID, &actual
		mergedExpected := map[string]any{}
		for key, value := range previous.Expected {
			mergedExpected[key] = value
		}
		for key, value := range expected {
			mergedExpected[key] = value
		}
		expected = mergedExpected
		if userPath == "" {
			userPath = previous.UserPath
		}
	}
	if err := validateMockScopes(ctx, mock); err != nil {
		return nil, err
	}
	suppliedMock := mock
	if base != nil {
		var err error
		mock, err = mergeDraftMockScopes(previous.MockScopes, mock)
		if err != nil {
			return nil, err
		}
	}
	config, session, e := gateway.Start(ctx, workspace, "generate")
	if e != nil {
		return nil, e
	}
	bundle, e := o.LoadContext(ctx, workspace, documentRefs)
	if e != nil {
		return nil, e
	}
	contextPayload, e := json.Marshal(map[string]any{"userPath": userPath, "expected": expected, "mock": mock, "suppliedMock": suppliedMock, "baseDraft": baseline, "documents": bundle})
	if e != nil {
		return nil, errors.New("CASE_PLAN_CONTEXT_INVALID")
	}
	prompt := "根据目标和显式上下文生成可审阅 Flow 草稿；Mock 规则和步骤都是待验证提案，不执行、不冻结、不产生通过结论。Flow 的 case 必须是标题字符串，不能嵌套 name/app/device。App 由工作区配置提供；launch 和 terminate 是字符串步骤，不带 App ID。platforms、runtimeKinds、requires、inputs、network、steps、setup、cleanup、reset、recovery 都是根字段；只写需求需要的字段。runtimeKinds 只能是 physical/simulator 数组。inputs 是参数名到 string 类型声明的映射，valueFrom/equalsFrom 引用它；固定文本用 value/equals 并给 YAML 字符串加引号。recovery 如需声明，必须同时提供 max 和 baseline（beforeEach 或 reset），max: 0 禁用用例恢复。操作使用 launch/terminate/tap/type/key/wait/until/scroll/scrollIntoView/swipe/gesture/check/act/web，不要编造其他步骤或把示例操作添加到需求之外。下面是可编译的语法示例，仅说明格式，不代表业务要求或实际元素：\n" + flowPlanningExample + flowPlanningReference + "\n网络检查使用 check: {id: <network obligation>, network: {rule: <mock rule id>, within: \"10s\"}}，network.scope 必须引用 mockScopes 中存在的 scope，rule 必须属于该 scope，并在 requires 中声明 network 检查。本次 suppliedMock 是明确给定的规则，必须原样保留。新建时已有 Mock 不得替换、增删。续写时 baseDraft 是指定历史 revision 的完整底稿（其中需求上下文是当时事实，不是本次重新读取的文件）；默认保留其 inputs 声明、requires 义务及全部检查条件和触发位置，按新需求生成同一用例的完整 Flow，不只输出新增片段。明确的新需求可以提议修改或删除既有判据，系统会保存可审阅差异并停止自动执行；自由文本 expected 只是需求上下文，不证明新判据正确，也不授权静默改变旧检查。续写可提议修改或增加原 Mock 规则，未提及的旧 scope/规则由系统保留，不能静默删除；suppliedMock 同名规则不得改写。本次 documents 是显式提供的需求与测试说明。Test 不读取被测 App 源码或研发知识库。没有已有 Mock 时，可以基于目标、expected、userPath 和显式 documentRefs 需求/协议说明中的接口依据，在同一次输出的可选 mockScopes 中提议规范 NetworkRule；缺乏接口依据则生成 UI-only 草稿，不能捏造接口已真实存在或流量已捕获。不要把当前观察值自动当成业务预期。实际 Mock 命中和业务结果必须后续运行验证，不能直接应用到手工网络会话。\n目标：" + goal + "\n上下文：" + string(contextPayload)
	value, e := gateway.Generate(ctx, workspace, workspace, config, session, "PlannedCase", nil, prompt)
	if e != nil {
		return nil, e
	}
	title, _ := value["title"].(string)
	source, _ := value["source"].(string)
	if title == "" || source == "" {
		return nil, errors.New("CASE_PLAN_UNVERIFIED")
	}
	if proposed, present := value["mockScopes"]; present {
		scopes, ok := proposed.(map[string]any)
		if !ok {
			return nil, errors.New("CASE_PLAN_MOCK_SCOPE_INVALID")
		}
		if err := validateMockScopes(ctx, scopes); err != nil {
			return nil, err
		}
		if base != nil {
			if err := suppliedMockConflict(suppliedMock, scopes); err != nil {
				return nil, err
			}
			mock, e = mergeDraftMockScopes(mock, scopes)
			if e != nil {
				return nil, e
			}
		} else if len(mock) > 0 {
			original, _ := json.Marshal(mock)
			candidate, _ := json.Marshal(scopes)
			if !bytes.Equal(original, candidate) {
				return nil, errors.New("CASE_PLAN_MOCK_CONFLICT")
			}
		} else {
			mock = scopes
		}
	}
	if err := validateMockScopes(ctx, mock); err != nil {
		return nil, err
	}
	if err := validatePlannedMockReferences(source, mock); err != nil {
		return nil, err
	}
	if expected == nil {
		expected = map[string]any{}
	}
	metadata := map[string]any{"publicExplanation": value["publicExplanation"], "expected": expected, "userPath": userPath, "contextDigest": bundle.Digest, "contextRefs": bundle.Documents, "documentRefs": append([]string{}, documentRefs...)}
	if base != nil {
		metadata["baseCase"] = *base
	}
	return o.saveDraft(ctx, workspace, caseID, title, source, "flow", previous.Inputs, mock, revision, metadata)
}

func mergeDraftMockScopes(original, proposed map[string]any) (map[string]any, error) {
	merged := map[string]any{}
	for scope, rules := range original {
		merged[scope] = rules
	}
	for scope, raw := range proposed {
		var old, next []map[string]any
		before, err := json.Marshal(merged[scope])
		if err != nil {
			return nil, errors.New("MOCK_SCOPE_INVALID")
		}
		after, err := json.Marshal(raw)
		if err != nil || contracts.DecodeJSON(before, &old) != nil || contracts.DecodeJSON(after, &next) != nil {
			return nil, errors.New("MOCK_SCOPE_INVALID")
		}
		positions := map[string]int{}
		for index, rule := range old {
			id, _ := rule["id"].(string)
			positions[id] = index
		}
		for _, rule := range next {
			id, _ := rule["id"].(string)
			if index, exists := positions[id]; exists {
				old[index] = rule
			} else {
				positions[id] = len(old)
				old = append(old, rule)
			}
		}
		merged[scope] = old
	}
	return merged, nil
}

func suppliedMockConflict(supplied, proposed map[string]any) error {
	for scope, raw := range supplied {
		var fixed, next []map[string]any
		before, _ := json.Marshal(raw)
		after, _ := json.Marshal(proposed[scope])
		if contracts.DecodeJSON(before, &fixed) != nil || contracts.DecodeJSON(after, &next) != nil {
			return errors.New("MOCK_SCOPE_INVALID")
		}
		for _, candidate := range next {
			for _, rule := range fixed {
				if candidate["id"] == rule["id"] {
					a, _ := json.Marshal(candidate)
					b, _ := json.Marshal(rule)
					if !bytes.Equal(a, b) {
						return errors.New("CASE_PLAN_MOCK_CONFLICT")
					}
				}
			}
		}
	}
	return nil
}

// The same canonical request schema bounds planner proposals and edited drafts.
// Validate the raw map before typed decoding so unknown rule fields cannot vanish.
func validateMockScopes(ctx context.Context, mock map[string]any) error {
	if mock == nil {
		return nil
	}
	if err := contracts.Validate("method:case.save", map[string]any{"title": "draft", "source": "draft", "sourceKind": "flow", "mockScopes": mock}); err != nil {
		return fmt.Errorf("MOCK_SCOPE_INVALID: %w", err)
	}
	for scope, raw := range mock {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return err
		}
		var rules []netplane.Rule
		if err := json.Unmarshal(encoded, &rules); err != nil {
			return fmt.Errorf("MOCK_SCOPE_INVALID: %s", scope)
		}
		if err := netplane.ValidateRules(ctx, rules); err != nil {
			return fmt.Errorf("MOCK_SCOPE_INVALID %s: %w", scope, err)
		}
		if err := netplane.ValidateRuleSelection(rules); err != nil {
			return fmt.Errorf("MOCK_SCOPE_INVALID %s: %w", scope, err)
		}
	}
	return nil
}

// This only checks Mock references in the structured Flow. The Worker remains
// the full Flow compiler. Text, comments and rules in another scope cannot
// satisfy the required network check.
func validatePlannedMockReferences(source string, mock map[string]any) error {
	decoder := yaml.NewDecoder(strings.NewReader(source))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return errors.New("CASE_PLAN_FLOW_INVALID")
	}
	var noAliases func(*yaml.Node) bool
	noAliases = func(n *yaml.Node) bool {
		if n.Kind == yaml.AliasNode {
			return false
		}
		for _, child := range n.Content {
			if !noAliases(child) {
				return false
			}
		}
		return true
	}
	var extra yaml.Node
	if !noAliases(&document) || decoder.Decode(&extra) != io.EOF {
		return errors.New("CASE_PLAN_FLOW_INVALID")
	}
	var flow map[string]any
	if err := document.Decode(&flow); err != nil {
		return errors.New("CASE_PLAN_FLOW_INVALID")
	}
	title, _ := flow["case"].(string)
	steps, stepsOK := flow["steps"].([]any)
	requires, requiresOK := flow["requires"].(map[string]any)
	if title == "" || !stepsOK || !requiresOK {
		return errors.New("CASE_PLAN_FLOW_INVALID")
	}
	network, _ := flow["network"].(map[string]any)
	scope, _ := network["scope"].(string)
	if len(mock) > 0 && scope == "" {
		return errors.New("CASE_PLAN_MISSING_NETWORK_SCOPE")
	}
	rules := map[string]bool{}
	if scope != "" {
		raw, ok := mock[scope]
		if !ok {
			return errors.New("CASE_PLAN_NETWORK_SCOPE_MISSING")
		}
		encoded, _ := json.Marshal(raw)
		var list []netplane.Rule
		if json.Unmarshal(encoded, &list) != nil {
			return errors.New("CASE_PLAN_MOCK_SCOPE_INVALID")
		}
		for _, rule := range list {
			rules[rule.ID] = true
		}
	}
	checked := false
	for _, raw := range steps {
		step, _ := raw.(map[string]any)
		check, _ := step["check"].(map[string]any)
		match, present := check["network"]
		if !present {
			continue
		}
		matcher, _ := match.(map[string]any)
		rule, _ := matcher["rule"].(string)
		id, _ := check["id"].(string)
		obligation := requires[id]
		source, _ := obligation.(string)
		required := true
		if detail, ok := obligation.(map[string]any); ok {
			source, _ = detail["source"].(string)
			required = detail["required"] != false
		}
		if len(step) != 1 || check["ui"] != nil || source != "network" || !rules[rule] || scope == "" {
			return errors.New("CASE_PLAN_NETWORK_RULE_MISSING")
		}
		if required {
			checked = true
		}
	}
	if len(mock) > 0 && !checked {
		return errors.New("CASE_PLAN_NETWORK_RULE_MISSING")
	}
	return nil
}
