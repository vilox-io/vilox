package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

func (o *Orchestrator) TryDraft(ctx context.Context, workspace, caseID string, devices []string) (contracts.Run, error) {
	return o.TryDraftWithOptions(ctx, workspace, caseID, devices, false, false)
}

func (o *Orchestrator) TryDraftWithOptions(ctx context.Context, workspace, caseID string, devices []string, borrowManualNetwork, allowFlaky bool) (contracts.Run, error) {
	var draft struct {
		WorkspaceID, Title, Source, SourceKind string
		Inputs                                 map[string]string
		MockScopes                             map[string]any
	}
	if _, e := o.Store.Get(ctx, "case_draft", caseID, &draft); e != nil {
		return contracts.Run{}, e
	}
	if draft.WorkspaceID != workspace {
		return contracts.Run{}, errors.New("FORBIDDEN")
	}
	if draft.SourceKind != "flow" {
		return contracts.Run{}, errors.New("COLLECT_TYPESCRIPT_DRAFT_FROM_ENTRY_MODULE")
	}
	config := map[string]any{}
	if draft.MockScopes != nil {
		config["mockScopes"] = draft.MockScopes
	}
	definition, e := o.Collect(ctx, workspace, []string{}, config, draft.Source, draft.Inputs)
	if e != nil {
		return contracts.Run{}, e
	}
	return o.Start(ctx, workspace, definition.DefinitionHash, devices, "draft", allowFlaky, borrowManualNetwork)
}
func (o *Orchestrator) PlanDraft(ctx context.Context, workspace, goal string, gateway *model.Gateway) (any, error) {
	return o.PlanDraftWithContext(ctx, workspace, goal, nil, nil, "", nil, nil, nil, gateway)
}

// PlanDraftWithContext is the only model planning path. It receives the
// supplied Mock, user path and explicit source/knowledge snapshot instead of
// asking the model to guess project context from cwd or hidden files.
func (o *Orchestrator) PlanDraftWithContext(ctx context.Context, workspace, goal string, expected map[string]any, mock map[string]any, userPath string, sourceRefs []string, knowledgeRoots []string, budget map[string]any, gateway *model.Gateway) (any, error) {
	if goal == "" || len(goal) > 8000 {
		return nil, errors.New("CASE_GOAL_REQUIRED")
	}
	if scopes, ok := mock["scopes"].(map[string]any); ok {
		mock = scopes
	}
	if err := validateMockScopes(ctx, mock); err != nil {
		return nil, err
	}
	config, session, e := gateway.Start(ctx, workspace, "planner")
	if e != nil {
		return nil, e
	}
	if e = restrictBudget(&config.Budget, budget); e != nil {
		return nil, e
	}
	bundle, e := o.LoadContext(ctx, workspace, sourceRefs, knowledgeRoots)
	if e != nil {
		return nil, e
	}
	contextPayload, _ := json.Marshal(map[string]any{"userPath": userPath, "expected": expected, "mock": mock, "knowledge": bundle})
	prompt := "根据目标和显式上下文生成可审阅 Flow 草稿。只提议步骤和检查项，不执行、不冻结、不产生通过结论。Flow 使用 case/requires/inputs/network/steps，步骤仅 launch/terminate/tap/type/wait/check。网络检查使用 check: {id: <network obligation>, network: {rule: <mock rule id>, within: \"10s\"}}，并且 network.scope 必须引用请求提供的 Mock scope。不要把当前观察值自动当成业务预期；请求中的 Mock 只用于生成冻结 scope 和命中检查。\n目标：" + goal + "\n上下文：" + string(contextPayload)
	value, e := gateway.Decide(ctx, workspace, workspace, config, session, "PlannedCase", nil, prompt)
	if e != nil {
		return nil, e
	}
	title, _ := value["title"].(string)
	source, _ := value["source"].(string)
	if title == "" || source == "" {
		return nil, errors.New("CASE_PLAN_UNVERIFIED")
	}
	if len(mock) > 0 && !strings.Contains(source, "network:") {
		return nil, errors.New("CASE_PLAN_MISSING_NETWORK_SCOPE")
	}
	if len(mock) > 0 {
		scopeFound := false
		for scope := range mock {
			pattern := `(?m)(^|[,{\s])scope:\s*["']?` + regexp.QuoteMeta(scope) + `["']?(\s|,|}|$)`
			if regexp.MustCompile(pattern).MatchString(source) {
				scopeFound = true
				break
			}
		}
		if !scopeFound {
			return nil, errors.New("CASE_PLAN_NETWORK_SCOPE_MISSING")
		}
		for _, raw := range mock {
			encoded, _ := json.Marshal(raw)
			var rules []netplane.Rule
			if json.Unmarshal(encoded, &rules) != nil {
				return nil, errors.New("CASE_PLAN_MOCK_SCOPE_INVALID")
			}
			foundRule := false
			for _, rule := range rules {
				pattern := `(?m)(^|[,{\s])rule:\s*["']?` + regexp.QuoteMeta(rule.ID) + `["']?(\s|,|}|$)`
				if regexp.MustCompile(pattern).MatchString(source) {
					foundRule = true
				}
			}
			if !foundRule {
				return nil, errors.New("CASE_PLAN_NETWORK_RULE_MISSING")
			}
		}
	}
	draft, err := o.SaveDraft(ctx, workspace, "", title, source, "flow", nil)
	if err != nil {
		return nil, err
	}
	caseID, _ := draft["caseId"].(string)
	if caseID != "" {
		var stored map[string]any
		revision, getErr := o.Store.Get(ctx, "case_draft", caseID, &stored)
		if getErr != nil {
			return nil, getErr
		}
		stored["mockScopes"] = mock
		stored["expected"] = expected
		stored["userPath"] = userPath
		stored["contextDigest"] = bundle.Digest
		stored["contextRefs"] = bundle.Documents
		if putErr := o.Store.Batch(ctx, []store.Doc{{Kind: "case_draft", ID: caseID, Workspace: workspace, Value: stored, Expected: &revision}}, "case.context_attached", caseID, map[string]any{"contextDigest": bundle.Digest}); putErr != nil {
			return nil, putErr
		}
	}
	return draft, nil
}

func validateMockScopes(ctx context.Context, mock map[string]any) error {
	for scope, raw := range mock {
		if scope == "" {
			return errors.New("MOCK_SCOPE_REQUIRED")
		}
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
	}
	return nil
}
