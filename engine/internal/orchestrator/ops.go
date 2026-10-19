package orchestrator

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

func getString(p map[string]any, key string) string { s, _ := p[key].(string); return s }
func object(p map[string]any, key string) map[string]any {
	m, _ := p[key].(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}
func (o *Orchestrator) Op(ctx context.Context, principal authz.Principal, workspace, attemptID, operation string, params map[string]any) (any, error) {
	if principal.Kind != "worker" || principal.AttemptID != attemptID || !principal.Has("attempt", workspace) {
		return nil, errors.New("FORBIDDEN")
	}
	leave, err := o.enterAttemptOp(attemptID)
	if err != nil {
		return nil, err
	}
	defer leave()
	var a contracts.Attempt
	if _, e := o.Store.Get(ctx, "attempt", attemptID, &a); e != nil {
		return nil, e
	}
	if a.SealedAt != "" {
		return nil, errors.New("ATTEMPT_SEALED")
	}
	r, e := o.Status(ctx, workspace, a.RunID)
	if e != nil {
		return nil, e
	}
	if a.Lifecycle != "running" {
		return nil, errors.New("ATTEMPT_NOT_RUNNING")
	}
	w, e := o.Workspace(ctx, workspace)
	if e != nil {
		return nil, e
	}
	w, e = o.frozenWorkspace(ctx, a, w)
	if e != nil {
		return nil, e
	}
	switch operation {
	case "launch", "terminate", "tap", "type", "swipe", "key", "gesture":
		if r.CancelRequested || contains(r.CancelledDeviceIDs, a.DeviceID) {
			return nil, &authority.Error{Code: "INPUT_FENCED", NotAdmitted: true}
		}
		actual := make(map[string]any, len(params))
		for k, v := range params {
			actual[k] = v
		}
		id := getString(actual, "inputId")
		delete(actual, "inputId")
		if id == "" {
			return nil, errors.New("INPUT_ID_REQUIRED")
		}
		d, e := o.Authority.Device(ctx, a.DeviceID)
		if e != nil {
			return nil, e
		}
		target := w.Apps[d.Platform]
		if target == "" {
			return nil, errors.New("WORKSPACE_APP_NOT_DECLARED")
		}
		actual["app"] = target
		if operation == "launch" || operation == "terminate" {
			var def workersup.Definition
			if _, err := o.Store.Get(ctx, "definition", a.DefinitionHash, &def); err != nil {
				return nil, err
			}
			apps, _ := def.Config["app"].(map[string]any)
			platformApp, _ := apps[d.Platform].(map[string]any)
			if args, ok := platformApp["arguments"].(map[string]any); ok {
				actual["arguments"] = args
			}
			if ability, ok := platformApp["abilityName"].(string); ok {
				actual["abilityName"] = ability
			}
		}

		obsID := ""
		if operation != "launch" && operation != "terminate" {
			obs, e := o.Authority.Observe(ctx, workspace, a.HoldID)
			if e != nil {
				return nil, e
			}
			if obs.AppContext != target && !contains(w.AllowedApps[d.Platform], obs.AppContext) {
				return nil, errors.New("APP_CONTEXT_OUT_OF_SCOPE")
			}
			obsID = obs.ObsID
		}
		if operation == "type" {
			if ref, ok := actual["text"].(map[string]any); ok {
				secretRef := getString(ref, "$secret")
				allowed := false
				refs, _ := w.Policy["secretRefs"].([]any)
				for _, v := range refs {
					if v == secretRef {
						allowed = true
					}
				}
				if !allowed {
					return nil, errors.New("SECRET_REF_NOT_ALLOWED")
				}
				pc, _, e := o.privacyBoundary(ctx, workspace)
				if e != nil {
					return nil, e
				}
				secret, e := pc.Secret(secretRef)
				if e != nil {
					return nil, e
				}
				k, e := o.Privacy.WorkspaceKey(workspace)
				if e != nil {
					return nil, e
				}
				mac := hmac.New(sha256.New, k)
				mac.Write(secret)
				actual["text"] = map[string]any{"$secret": secretRef, "$version": hex.EncodeToString(mac.Sum(nil))}
				opaque := actual["text"]
				_ = opaque /* authority persists reference only; provider resolution is a privileged final step */
			}
		}
		i, e := o.Authority.Input(ctx, workspace, a.HoldID, attemptID, id, operation, actual, obsID)
		if e != nil {
			var uncertain *authority.Error
			if errors.As(e, &uncertain) && uncertain.Code == "INPUT_UNCERTAIN" {
				stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				o.Authority.Stop(stopCtx, workspace, a.DeviceID)
				cancel()
			}
		}
		return i, e
	case "observe":
		return o.Authority.Observe(ctx, workspace, a.HoldID)
	case "wait":
		timeout := durationParam(params, 10000)
		end := time.Now().Add(timeout)
		for {
			obs, e := o.Authority.Observe(ctx, workspace, a.HoldID)
			if e != nil {
				return nil, e
			}
			if len(authority.Find(obs.Tree, object(params, "selector"))) > 0 {
				return obs, nil
			}
			if time.Now().After(end) {
				return nil, errors.New("OBSERVATION_WAIT_TIMEOUT")
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
	case "check.ui":
		return o.checkUI(ctx, w, a, params)
	case "check.network":
		return o.checkNetwork(ctx, w, a, params)
	case "check.backend":
		return o.checkBackend(ctx, w, a, params)
	case "check.value":
		actual, _ := json.Marshal(params["actual"])
		expected, _ := json.Marshal(params["expected"])
		status := "pass"
		if !bytes.Equal(actual, expected) {
			status = "fail"
		}
		item, e := o.Evidence.Put(ctx, workspace, "author_value", []byte(`{"method":"author-value"}`), false, "masked")
		if e != nil {
			return nil, e
		}
		return o.recordCheck(ctx, w, a, getString(params, "obligationId"), "value", "author-value", status, []string{item.EvidenceID}, "")
	case "check.visual":
		return o.checkVisual(ctx, w, a, params)
	case "backend":
		return o.backend(ctx, w, a, params)
	case "fixture.open":
		name := getString(params, "name")
		if name == "" {
			return nil, errors.New("FIXTURE_NAME_REQUIRED")
		}
		c := contracts.ResourceClosure{ResourceID: attemptID + ":fixture:" + name, Kind: "fixture", OwnerScope: "attempt", OwnerID: attemptID, DeviceID: a.DeviceID, Critical: false, RequiredForVerdict: true, Status: "pending"}
		return c, o.Store.Put(ctx, "closure", c.ResourceID, workspace, c)
	case "fixture.close":
		id := attemptID + ":fixture:" + getString(params, "name")
		var c contracts.ResourceClosure
		if _, e := o.Store.Get(ctx, "closure", id, &c); e != nil {
			return nil, e
		}
		status := getString(params, "status")
		if status != "closed" && status != "unresolved" {
			return nil, errors.New("INVALID_CLOSURE_STATUS")
		}
		c.Status = status
		c.ProofRef = "worker_teardown:" + attemptID
		return c, o.Store.Put(ctx, "closure", id, workspace, c)
	default:
		return nil, errors.New("UNKNOWN_OPERATION")
	}
}
func durationParam(p map[string]any, defaultMs int) time.Duration {
	n, ok := p["timeoutMs"].(float64)
	if !ok {
		return time.Duration(defaultMs) * time.Millisecond
	}
	if n < 1 {
		n = 1
	}
	if n > 60000 {
		n = 60000
	}
	return time.Duration(n) * time.Millisecond
}
func (o *Orchestrator) recordCheck(ctx context.Context, w contracts.Workspace, a contracts.Attempt, id, source, strength, status string, refs []string, message string) (contracts.CheckResult, error) {
	lockRaw, _ := o.attemptLocks.LoadOrStore(a.AttemptID, &sync.Mutex{})
	lock := lockRaw.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	revision, readErr := o.Store.Get(ctx, "attempt", a.AttemptID, &a)
	if readErr != nil {
		return contracts.CheckResult{}, readErr
	}
	if a.SealedAt != "" {
		return contracts.CheckResult{}, errors.New("ATTEMPT_SEALED")
	}
	index := -1
	for i, c := range a.Checks {
		if c.ObligationID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return contracts.CheckResult{}, errors.New("CHECK_NOT_FROZEN")
	}
	c := a.Checks[index]
	if c.Status != "not_run" {
		return contracts.CheckResult{}, errors.New("CHECK_ALREADY_RECORDED")
	}
	if c.Source != source {
		return c, errors.New("CHECK_SOURCE_MISMATCH")
	}
	c.Method = "deterministic"
	if c.SourceStrength != "" && c.SourceStrength != strength && !(source == "network" && c.SourceStrength == "route-only" && strength == "target-app") {
		status = "unverified"
	}
	c.Status = status
	c.SourceStrength = strength
	c.EvidenceRefs = refs
	inputs, e := o.Authority.Inputs(ctx, a.RunID)
	if e != nil {
		return c, e
	}
	for _, i := range inputs {
		if i.AttemptID == a.AttemptID && (i.Settlement == "unknown_maybe_dispatched" || i.Settlement == "unknown_in_flight") {
			c.AfterUnknownInput = true
		}
	}
	pc, guard, e := o.privacyBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return contracts.CheckResult{}, e
	}
	c.Message = pc.RedactValue(message).(string)
	a.Checks[index] = c
	a.EvidenceRefs = append(a.EvidenceRefs, refs...)
	if e = o.Store.Batch(ctx, []store.Doc{guard, {Kind: "attempt", ID: a.AttemptID, Workspace: w.WorkspaceID, Value: a, Expected: &revision}}, "attempt.check_recorded", a.AttemptID, pc.RedactValue(map[string]any{"obligationId": id, "status": c.Status})); e != nil {
		return contracts.CheckResult{}, e
	}
	view, e := o.protectedValue(ctx, w.WorkspaceID, c)
	if e != nil {
		return contracts.CheckResult{}, e
	}
	raw, e := json.Marshal(view)
	if e == nil {
		e = json.Unmarshal(raw, &c)
	}
	return c, e
}
func (o *Orchestrator) checkUI(ctx context.Context, w contracts.Workspace, a contracts.Attempt, p map[string]any) (contracts.CheckResult, error) {
	if matcher := getString(p, "matcher"); matcher != "text" && matcher != "visible" {
		return contracts.CheckResult{}, errors.New("UNKNOWN_UI_MATCHER")
	}
	if getString(p, "matcher") == "text" {
		if _, ok := p["expected"].(string); !ok {
			return contracts.CheckResult{}, errors.New("UI_TEXT_EXPECTATION_REQUIRED")
		}
	}
	d, e := o.Authority.Device(ctx, a.DeviceID)
	if e != nil {
		return contracts.CheckResult{}, e
	}
	selector := object(p, "selector")
	status, message := "fail", "element did not satisfy the expectation"
	var obs contracts.Observation
	waitBudget := time.Duration(0)
	if _, explicit := p["timeoutMs"]; explicit {
		waitBudget = durationParam(p, 10000)
	}
	end := time.Now().Add(waitBudget)
	for {
		current, observeErr := o.Authority.Observe(ctx, w.WorkspaceID, a.HoldID)
		if observeErr != nil {
			return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "ui", "platform-tree", "unverified", []string{}, "observation unavailable")
		}
		obs = current
		matches := authority.Find(obs.Tree, selector)
		status, message = "fail", "element did not satisfy the expectation"
		if selectorNeedsMaskedText(obs.Tree, selector) {
			status = "unverified"
			message = "selector requires text hidden by the workspace privacy policy"
			break
		}
		if len(matches) == 1 {
			if getString(p, "matcher") == "text" && matches[0].Sensitive {
				status = "unverified"
				message = "text comparison requires protected original text; only a masked observation is available"
			} else if getString(p, "matcher") == "text" && matches[0].Text != getString(p, "expected") {
				message = "matched element text has not reached the expected value"
			} else if obs.AppContext != w.Apps[d.Platform] && !contains(w.AllowedApps[d.Platform], obs.AppContext) {
				status = "unverified"
				message = "foreground App is outside the declared workspace scope"
			} else if !obs.AfterSettled || obs.Mask != "masked" {
				status = "unverified"
				message = "observation is not a settled masked observation"
			} else {
				status = "pass"
				message = ""
				break
			}
		}
		if waitBudget == 0 || time.Now().After(end) {
			break
		}
		select {
		case <-ctx.Done():
			return contracts.CheckResult{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "ui", "platform-tree", status, []string{obs.TreeRef, obs.ScreenshotRef}, message)
}

func selectorNeedsMaskedText(nodes []contracts.UINode, selector map[string]any) bool {
	if _, needsText := selector["text"]; !needsText {
		return false
	}
	for _, node := range nodes {
		if node.Sensitive {
			possible := true
			for key, value := range selector {
				switch key {
				case "text":
				case "id":
					possible = possible && node.ID == value
				case "nodeId":
					possible = possible && node.NodeID == value
				default:
					possible = false
				}
			}
			if possible {
				return true
			}
		}
		if selectorNeedsMaskedText(node.Children, selector) {
			return true
		}
	}
	return false
}
func (o *Orchestrator) checkNetwork(ctx context.Context, w contracts.Workspace, a contracts.Attempt, p map[string]any) (contracts.CheckResult, error) {
	if a.BindingID == "" {
		return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "network", "route-only", "unverified", []string{}, "network binding not activated")
	}
	ruleID := getString(p, "rule")
	exists, err := o.Net.RuleExists(ctx, w.WorkspaceID, a.BindingID, ruleID)
	if err != nil {
		return contracts.CheckResult{}, err
	}
	if !exists {
		return contracts.CheckResult{}, errors.New("FROZEN_MOCK_RULE_MISSING")
	}
	end := time.Now().Add(durationParam(p, 10000))
	for {
		flows, e := o.Net.Flows(ctx, w.WorkspaceID, a.BindingID)
		if e != nil {
			return contracts.CheckResult{}, e
		}
		for _, f := range flows {
			if f.BindingID != a.BindingID || a.BindingID == "" || f.RuleID != ruleID {
				continue
			}
			status := "pass"
			strength := "route-only"
			if f.AppIdentity == "verified" {
				strength = "target-app"
			}
			if f.Incomplete {
				status = "unverified"
			}
			expectedStrength := ""
			for _, c := range a.Checks {
				if c.ObligationID == getString(p, "obligationId") {
					expectedStrength = c.SourceStrength
				}
			}
			if expectedStrength == "target-app" && f.AppIdentity != "verified" {
				status = "unverified"
			}
			item, e := o.Evidence.Put(ctx, w.WorkspaceID, "network_flow", evidenceJSON(f), false, "masked")
			if e != nil {
				return contracts.CheckResult{}, e
			}
			return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "network", strength, status, []string{item.EvidenceID}, "")
		}
		if time.Now().After(end) {
			return o.recordCheck(ctx, w, a, getString(p, "obligationId"), "network", "route-only", "fail", []string{}, "rule not observed within current binding window")
		}
		select {
		case <-ctx.Done():
			return contracts.CheckResult{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
func evidenceJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// The author-facing port returns only the protected result. The private
// exchange is also used by host checks, which compare original values from
// this exact request without exposing them through an op or model tool.
func (o *Orchestrator) backend(ctx context.Context, w contracts.Workspace, a contracts.Attempt, p map[string]any) (any, error) {
	exchange, err := o.exchangeBackend(ctx, w, a, p, false)
	if err != nil {
		return nil, err
	}
	return exchange.public, nil
}

type backendExchange struct {
	public any
	raw    any
	rawRef string
}

func (o *Orchestrator) exchangeBackend(ctx context.Context, w contracts.Workspace, a contracts.Attempt, p map[string]any, captureRaw bool) (exchange *backendExchange, resultErr error) {
	method := getString(p, "method")
	if method != "GET" && method != "POST" && method != "DELETE" && method != "PUT" {
		return nil, errors.New("BACKEND_METHOD_NOT_ALLOWED")
	}
	if len(w.BackendOrigins) != 1 {
		return nil, errors.New("declare one explicit test backend origin")
	}
	base, e := url.Parse(w.BackendOrigins[0])
	if e != nil || base.Host == "" || base.User != nil {
		return nil, errors.New("invalid backend origin")
	}
	rel, e := url.Parse(getString(p, "path"))
	if e != nil || rel.IsAbs() || rel.Host != "" || !strings.HasPrefix(rel.Path, "/") || strings.HasPrefix(rel.Path, "//") {
		return nil, errors.New("BACKEND_PATH_OUT_OF_SCOPE")
	}
	target := base.ResolveReference(rel)
	if target.Scheme != "http" && target.Scheme != "https" {
		return nil, errors.New("BACKEND_SCHEME_NOT_ALLOWED")
	}
	materialization, materializationGuard, e := o.privacyBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return nil, e
	}
	uses := []backendSecretUse{}
	body, e := resolveBackendSecrets(w, materialization, p["body"], "", &uses)
	if e != nil {
		return nil, e
	}
	pc, guard, e := o.privacyBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return nil, e
	}
	if materializationGuard.Expected == nil || guard.Expected == nil || *materializationGuard.Expected != *guard.Expected {
		return nil, errors.New("WORKSPACE_PRIVACY_POLICY_CHANGED")
	}
	if e = o.checkBackendSecretPolicy(ctx, w.WorkspaceID, guard, pc, uses); e != nil {
		return nil, e
	}
	bytesBody, e := json.Marshal(body)
	if e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(bytesBody))
	if e != nil {
		return nil, e
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	// Remote effect certainty and a local request producer are distinct facts.
	// A lost mutation response keeps the fixture/attempt unresolved after the
	// original local request scope has closed; it cannot be retried blindly.
	resource := contracts.ResourceClosure{ResourceID: store.ID("backend"), Kind: "backend_effect", OwnerScope: "attempt", OwnerID: a.AttemptID, DeviceID: a.DeviceID, RequiredForVerdict: true, Status: "pending"}
	producer := resource
	producer.ResourceID += ":transport"
	producer.Kind = "backend_transport"
	producer.Critical = true
	result := resource
	result.ResourceID += ":result"
	result.Kind = "backend_result"
	if e = o.Store.Batch(ctx, []store.Doc{guard, {Kind: "closure", ID: resource.ResourceID, Workspace: w.WorkspaceID, Value: resource}, {Kind: "closure", ID: producer.ResourceID, Workspace: w.WorkspaceID, Value: producer}, {Kind: "closure", ID: result.ResourceID, Workspace: w.WorkspaceID, Value: result}}, "backend.planned", resource.ResourceID, nil); e != nil {
		return nil, e
	}
	withhold := func(cause error) (*backendExchange, error) {
		// This records local disclosure failure, not a new assertion about the
		// already-dispatched business effect. Neither fact authorizes a replay.
		result.Status = "unresolved"
		result.Reason = "author response was not completed under current privacy policy"
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := o.Store.Put(persist, "closure", result.ResourceID, w.WorkspaceID, result); err != nil {
			return nil, err
		}
		return nil, cause
	}
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer func() {
		transport.CloseIdleConnections()
		if closeErr := o.retireExecutionResource(context.Background(), w.WorkspaceID, producer, nil); closeErr != nil {
			exchange = nil
			resultErr = closeErr
		}
	}()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		resource.Status = "unresolved"
		resource.Reason = "unknown_effect"
		if writeErr := o.Store.Put(context.Background(), "closure", resource.ResourceID, w.WorkspaceID, resource); writeErr != nil {
			return nil, writeErr
		}
		return withhold(errors.New("BACKEND_UNKNOWN_EFFECT"))
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(io.LimitReader(resp.Body, 2<<20+1))
	if e != nil || len(b) > 2<<20 {
		resource.Status = "unresolved"
		resource.Reason = "response_incomplete"
		if writeErr := o.Store.Put(context.Background(), "closure", resource.ResourceID, w.WorkspaceID, resource); writeErr != nil {
			return nil, writeErr
		}
		return withhold(errors.New("BACKEND_RESPONSE_INCOMPLETE"))
	}
	resource.Status = "closed"
	resource.ProofRef = "http-response:" + workersup.Hash(b)
	if e = o.Store.Put(ctx, "closure", resource.ResourceID, w.WorkspaceID, resource); e != nil {
		return nil, e
	}
	pc, guard, e = o.privacyBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return withhold(e)
	}
	receipt := map[string]any{"method": method, "path": pc.RedactValue(rel.String()), "requestHash": workersup.Hash(pc.Redact(bytesBody)), "responseHash": workersup.Hash(pc.Redact(b)), "status": resp.StatusCode}
	if e = o.Store.Batch(ctx, []store.Doc{guard, privacyAudit(w.WorkspaceID, "backend.receipt", a.AttemptID, receipt)}, "backend.receipt", a.AttemptID, receipt); e != nil {
		return withhold(e)
	}
	var responseErr error
	var rawValue any
	if resp.StatusCode >= 400 {
		responseErr = fmt.Errorf("BACKEND_HTTP_%d", resp.StatusCode)
	} else if len(b) == 0 {
		rawValue = map[string]any{}
	} else if json.Unmarshal(b, &rawValue) != nil {
		responseErr = errors.New("BACKEND_INVALID_JSON")
	}
	rawRef := ""
	if captureRaw && responseErr == nil {
		item, err := o.Evidence.Put(ctx, w.WorkspaceID, "response_body", b, true, "unmasked")
		if err != nil {
			return withhold(err)
		}
		rawRef = item.EvidenceID
	}
	// Receipt persistence and returning a result to the author are separate
	// boundaries; a policy/Keychain change between them must withhold the latter.
	pc, guard, e = o.privacyBoundary(ctx, w.WorkspaceID)
	if e != nil {
		return withhold(e)
	}
	public := pc.RedactValue(rawValue)
	result.Status = "closed"
	result.ProofRef = "redacted-response-ready:" + workersup.Hash(evidenceJSON(public))
	if e = o.Store.Batch(ctx, []store.Doc{guard, {Kind: "closure", ID: result.ResourceID, Workspace: w.WorkspaceID, Value: result}}, "backend.response_ready", a.AttemptID, map[string]any{"privacyFingerprint": pc.Fingerprint(), "responseError": responseErr != nil}); e != nil {
		result.ProofRef = ""
		return withhold(e)
	}
	if responseErr != nil {
		return nil, responseErr
	}
	return &backendExchange{public: public, raw: rawValue, rawRef: rawRef}, nil
}

type backendSecretUse struct{ ref, path, value string }

func (o *Orchestrator) checkBackendSecretPolicy(ctx context.Context, workspace string, guard store.Doc, pc *privacy.Context, uses []backendSecretUse) error {
	var current contracts.Workspace
	revision, err := o.Store.Get(ctx, "workspace", workspace, &current)
	if err != nil {
		return err
	}
	if guard.Expected == nil || revision != *guard.Expected {
		return errors.New("WORKSPACE_PRIVACY_POLICY_CHANGED")
	}
	for _, use := range uses {
		if !declaredString(current.Policy["secretRefs"], use.ref) || !declaredString(current.Policy["backendSecretFields"], use.path) {
			return errors.New("BACKEND_SECRET_POLICY_CHANGED")
		}
		latest, secretErr := pc.Secret(use.ref)
		if secretErr != nil || !bytes.Equal(latest, []byte(use.value)) {
			return errors.New("BACKEND_SECRET_VERSION_CHANGED")
		}
	}
	return nil
}

func declaredString(values any, target string) bool {
	switch items := values.(type) {
	case []string:
		return contains(items, target)
	case []any:
		for _, value := range items {
			if value == target {
				return true
			}
		}
	}
	return false
}

func resolveBackendSecrets(w contracts.Workspace, pc *privacy.Context, v any, path string, uses *[]backendSecretUse) (any, error) {
	switch x := v.(type) {
	case map[string]any:
		if ref, ok := x["$secret"].(string); ok {
			allowed := false
			fields, _ := w.Policy["backendSecretFields"].([]any)
			for _, f := range fields {
				if f == path {
					allowed = true
				}
			}
			if !allowed {
				return nil, errors.New("BACKEND_SECRET_FIELD_NOT_ALLOWED")
			}
			refs, _ := w.Policy["secretRefs"].([]any)
			refAllowed := false
			for _, item := range refs {
				if item == ref {
					refAllowed = true
				}
			}
			if !refAllowed {
				return nil, errors.New("SECRET_REF_NOT_ALLOWED")
			}
			b, e := pc.Secret(ref)
			if e == nil {
				*uses = append(*uses, backendSecretUse{ref: ref, path: path, value: string(b)})
			}
			return string(b), e
		}
		out := map[string]any{}
		for k, item := range x {
			child := k
			if path != "" {
				child = path + "." + k
			}
			r, e := resolveBackendSecrets(w, pc, item, child, uses)
			if e != nil {
				return nil, e
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			r, e := resolveBackendSecrets(w, pc, item, fmt.Sprintf("%s[%d]", path, i), uses)
			if e != nil {
				return nil, e
			}
			out[i] = r
		}
		return out, nil
	default:
		return x, nil
	}
}
