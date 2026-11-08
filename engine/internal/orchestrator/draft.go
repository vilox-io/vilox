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
	"path/filepath"
	"strings"
)

type collectionDraft struct {
	WorkspaceID, Title, Source, SourceKind string
	Goal                                   string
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
	planningContext := map[string]any{}
	if draft.Goal != "" {
		planningContext["goal"] = draft.Goal
		if draft.BaseCase != nil {
			planningContext["baseCase"] = draft.BaseCase
		}
		config["planningContext"] = planningContext
	}
	if draft.ContextDigest == "" {
		// The original task survives author edits; an invalidated planning
		// snapshot does not become valid merely because that task is retained.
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
	planningContext["contextDigest"], planningContext["contextRefs"] = draft.ContextDigest, draft.ContextRefs
	planningContext["expected"], planningContext["userPath"] = draft.Expected, draft.UserPath
	planningContext["baseCase"], planningContext["documentRefs"] = draft.BaseCase, draft.DocumentRefs
	config["planningContext"] = planningContext
	return config, nil
}

func (o *Orchestrator) TryDraft(ctx context.Context, workspace, caseID string, expectedRevision int64, devices []string, networkSessions map[string]string, project string) (contracts.Run, error) {
	return o.TryDraftPrepared(ctx, workspace, caseID, expectedRevision, devices, networkSessions, project, "")
}

func (o *Orchestrator) TryDraftPrepared(ctx context.Context, workspace, caseID string, expectedRevision int64, devices []string, networkSessions map[string]string, project, definitionHash string) (contracts.Run, error) {
	return o.startDraftDefinition(ctx, workspace, caseID, expectedRevision, "draft", devices, networkSessions, project, definitionHash)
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

func (o *Orchestrator) collectDraftDefinition(ctx context.Context, workspace, caseID string, expectedRevision int64, project string) (collectedDraftDefinition, error) {
	return o.collectDraftDefinitionKind(ctx, workspace, caseID, expectedRevision, "draft", project)
}
func (o *Orchestrator) PlanDraft(ctx context.Context, workspace, goal string, gateway *model.Gateway) (any, error) {
	return o.PlanDraftWithContext(ctx, workspace, goal, nil, nil, "", nil, nil, gateway)
}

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
	const reference = "Network rules: exactly one rule is selected per request, by the most specific matching method/host/path, request headers, query and request-body fields; declaration order breaks ties. Rules are alternatives, not a pipeline: a mock response is not subsequently processed by a separate jsonPatch rule. For a fully mocked response, put the final expected JSON directly in the mock body. Use response jsonPatch to modify a real upstream response. Identical predicates make the later rule unreachable; represent sequential responses in one rule state.sequence. Native scroll uses a portable target and optional direction through native.scroll; native.action with action scroll moves one explicit container. UI text, visible and checked are separate matchers; an empty text check still requires an actual readable element. "
	const interruptionReference = "Interruption handling: emit ui.handleInterruption only when the supplied goal, user path, documents or base draft explicitly describe that popup and its task relevance. Params declare id, source, blocking and policy; App sources also require a portable blocker selector. For source.kind app, source.app must remain within workspace authorization: blocking true allows wait-until-hidden for an expected temporary blocker or tap-once with an explicitly supplied portable policy.target; both confirm the blocker disappears. Blocking false permits observe-only and sends no input. A tap is sent once; never add catch-and-retry or replay unknown input. For source.kind system, declare description, blocking true and a manual policy with actionable instructions; this raises a needs-manual error without clicking system UI or expanding permission. Do not invent system permission actions, claim automatic popup discovery, or assume an arbitrary custom mask is detectable. Do not infer a dismiss target from its position or label alone. Interruption handling is not a business assertion; retain the explicit business checks. "
	prompt := reference + interruptionReference + "根据目标和显式上下文返回 PlannedCase 的 AuthorPlan 结构化草稿。不能输出 JavaScript、TypeScript、imports 或字符串程序。系统只把声明的 AuthorPlanStep 静态编译成真实 @vilox/test TypeScript API 调用，不解释运行计划。App 由工作区授权，原生动作使用 native.action/scroll/collect 与 portable selector；禁止捕获局部 nodeId/坐标冒充稳定目标。options.requires 必须声明检查来源，setup/cleanup 是完整前后置步骤，模型操作只用 agent.act 且不能代替业务检查。固定输入直接放 params.text，固定期望放 expected，不使用 inputs/valueFrom。用户提供的 Mock 必须原样保留；可以基于显式协议资料提议缺失规则，不能捏造接口已存在或捕获已发生。续写必须保留完整底稿的既有检查与触发位置；修改旧判据会产生待审差异，不能自动通过。只读取本次显式文档和上下文，不读取被测 App 源码或研发知识库，不把观察值变成业务预期。\n目标：" + goal + "\n上下文：" + string(contextPayload)
	value, e := gateway.Generate(ctx, workspace, workspace, config, session, "PlannedCase", nil, prompt)
	if e != nil {
		return nil, e
	}
	title, _ := value["title"].(string)
	if title == "" || value["plan"] == nil {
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
	if err := validatePlannedMockReferences(value["plan"], mock); err != nil {
		return nil, err
	}
	if expected == nil {
		expected = map[string]any{}
	}
	metadata := map[string]any{"goal": goal, "publicExplanation": value["publicExplanation"], "expected": expected, "userPath": userPath, "contextDigest": bundle.Digest, "contextRefs": bundle.Documents, "documentRefs": append([]string{}, documentRefs...)}
	if base != nil {
		metadata["baseCase"] = *base
	}
	source, e := compileAuthorPlan(title, value["plan"])
	if e != nil {
		return nil, e
	}
	return o.saveDraft(ctx, workspace, caseID, title, source, "typescript", mock, revision, metadata)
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
	if err := contracts.Validate("method:case.save", map[string]any{"title": "draft", "source": "draft", "sourceKind": "typescript", "mockScopes": mock}); err != nil {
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

// Validate the controlled model plan before any TypeScript is generated.
func validatePlannedMockReferences(value any, mock map[string]any) error {
	if err := contracts.Validate("AuthorPlan", value); err != nil {
		return errors.New("CASE_PLAN_INVALID")
	}
	raw, _ := json.Marshal(value)
	var plan authorPlan
	if contracts.DecodeJSON(raw, &plan) != nil {
		return errors.New("CASE_PLAN_INVALID")
	}
	network, _ := plan.Options["network"].(map[string]any)
	scope, _ := network["scope"].(string)
	if len(mock) > 0 && scope == "" {
		return errors.New("CASE_PLAN_MISSING_NETWORK_SCOPE")
	}
	rules := map[string]bool{}
	if scope != "" {
		encoded, _ := json.Marshal(mock[scope])
		var list []netplane.Rule
		if mock[scope] == nil || contracts.DecodeJSON(encoded, &list) != nil {
			return errors.New("CASE_PLAN_NETWORK_SCOPE_MISSING")
		}
		for _, rule := range list {
			rules[rule.ID] = true
		}
	}
	checked := false
	requires, _ := plan.Options["requires"].(map[string]any)
	for _, step := range plan.Steps {
		if step.Operation != "check.network" && step.Operation != "net.request" {
			continue
		}
		id, _ := step.Params["obligationId"].(string)
		if id == "" {
			continue
		}
		source, _ := requires[id].(string)
		required := true
		if detail, ok := requires[id].(map[string]any); ok {
			source, _ = detail["source"].(string)
			required = detail["required"] != false
		}
		if source != "network" || !required {
			return errors.New("CASE_PLAN_NETWORK_CHECK_INVALID")
		}
		if step.Operation == "check.network" {
			rule, _ := step.Params["rule"].(string)
			if !rules[rule] {
				return errors.New("CASE_PLAN_NETWORK_RULE_MISSING")
			}
		}
		checked = true
	}
	if len(mock) > 0 && !checked {
		return errors.New("CASE_PLAN_MISSING_NETWORK_CHECK")
	}
	return nil
}
