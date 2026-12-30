package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/evidence"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

const (
	agentCheckTestWorkspace = "workspace_agent_check_test"
	agentCheckTestCase      = "cases/agent.vilox.ts"
	agentCheckTestDevice    = "device_agent_check_test"
	agentCheckTestSecret    = "protected-secret-visible-text"
)

type agentCheckProvider struct {
	*queueCancelProvider
	mu    sync.Mutex
	calls int
	raw   providers.RawObservation
	err   error
}

func (p *agentCheckProvider) Observe(context.Context, contracts.Device, contracts.ObservationProjection, providers.CaptureOptions) (providers.RawObservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	return p.raw, p.err
}

func (p *agentCheckProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

type agentCheckFixture struct {
	db          *store.Store
	ev          *evidence.Store
	model       *model.Gateway
	o           *Orchestrator
	run         *rundir.Run
	cell        *rundir.Cell
	c           *cellRun
	provider    *agentCheckProvider
	device      contracts.Device
	workspaceID string
}

func agentCheckTestPNG(t *testing.T) []byte {
	t.Helper()
	imageData := image.NewRGBA(image.Rect(0, 0, 2, 2))
	imageData.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, imageData); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buffer.Bytes()
}

func agentPublicRaw(t *testing.T, device contracts.Device) providers.RawObservation {
	t.Helper()
	return providers.RawObservation{
		Projection:    contracts.ObserveCombined,
		SessionID:     device.SessionID,
		TreeStructure: "hierarchical",
		Screenshot:    agentCheckTestPNG(t),
		Tree: []contracts.UINode{
			{
				NodeID: "node-checkout", Text: "Checkout", Enabled: true,
				Bounds: []int64{0, 0, 100, 40}, InputProtection: "public",
			},
			{
				NodeID: "node-submit", Text: "Submit", Enabled: true,
				Bounds: []int64{0, 40, 100, 80}, Editable: boolPointer(false),
				InputProtection: "public",
			},
		},
		AppContext: "dev.example.under_test",
		Viewport:   map[string]any{"width": 100, "height": 100},
	}
}

func agentProtectedRaw(t *testing.T, device contracts.Device, protection string, editable bool) providers.RawObservation {
	t.Helper()
	raw := agentPublicRaw(t, device)
	raw.Tree = []contracts.UINode{
		{
			NodeID: "node-protected", Text: agentCheckTestSecret, Enabled: true,
			Bounds: []int64{0, 0, 100, 40}, Editable: boolPointer(editable),
			InputProtection: protection,
		},
	}
	return raw
}

func boolPointer(value bool) *bool { return &value }

func newAgentCheckFixture(t *testing.T, raw providers.RawObservation) *agentCheckFixture {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open state store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatalf("open evidence store: %v", err)
	}
	workspaceRoot := t.TempDir()
	workspace := contracts.Workspace{
		WorkspaceID: agentCheckTestWorkspace, Name: "agent check test", Root: workspaceRoot,
		Apps:   map[string]string{"android": "dev.example.under_test"},
		Policy: map[string]any{}, Evidence: map[string]any{},
	}
	if err := db.Put(ctx, "workspace", workspace.WorkspaceID, workspace.WorkspaceID, workspace); err != nil {
		t.Fatalf("put workspace: %v", err)
	}
	device := contracts.Device{
		DeviceID: agentCheckTestDevice, Platform: "android", Kind: "simulator",
		PlatformIdentityRef: "android:emulator-agent-check", SessionID: "session-agent-check",
	}
	provider := &agentCheckProvider{
		queueCancelProvider: &queueCancelProvider{device: device},
		raw:                 raw,
	}
	auth := authority.New([]providers.Provider{provider})
	o := New(db, auth, ev, nil, &workersup.Supervisor{Store: db})
	gateway := model.New(db, ev)
	t.Cleanup(gateway.Close)
	o.SetModel(gateway)

	run, err := rundir.Create(workspaceRoot, rundir.Plan{
		Repeat: 1,
		Kind:   "run",
		Cases: []rundir.Case{{
			CaseID: agentCheckTestCase, Path: agentCheckTestCase, TestID: "test_agent_check",
		}},
		Devices: []string{device.DeviceID},
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	t.Cleanup(func() {
		_ = run.Finish(rundir.StatusFailed)
	})
	cell := run.Cell(agentCheckTestCase, device.DeviceID)
	if err := cell.BeginExecution(nil); err != nil {
		t.Fatalf("begin cell execution: %v", err)
	}
	c := &cellRun{
		o: o, runID: run.ID(), casePath: agentCheckTestCase, workspaceID: workspace.WorkspaceID,
		cell: cell, device: device, provider: provider, workspace: workspace,
		appID: "dev.example.under_test", attemptID: "attempt-agent-check",
		execution: ctx, observations: map[string]contracts.Observation{},
		failures: map[int]attemptFailure{}, recordings: map[string]*networkRecordingState{},
	}
	return &agentCheckFixture{
		db: db, ev: ev, model: gateway, o: o, run: run, cell: cell, c: c,
		provider: provider, device: device, workspaceID: workspace.WorkspaceID,
	}
}

type agentModelRequest struct {
	raw  []byte
	body map[string]any
}

type agentModelServer struct {
	mu       sync.Mutex
	server   *httptest.Server
	requests []agentModelRequest
	respond  func(map[string]any) (int, string)
}

func newAgentModelServer(t *testing.T, respond func(map[string]any) (int, string)) *agentModelServer {
	t.Helper()
	result := &agentModelServer{respond: respond}
	result.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		result.mu.Lock()
		result.requests = append(result.requests, agentModelRequest{raw: raw, body: body})
		result.mu.Unlock()
		status, payload := http.StatusInternalServerError, `{"error":"no response"}`
		if result.respond != nil {
			status, payload = result.respond(body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, payload)
	}))
	t.Cleanup(result.server.Close)
	return result
}

func (s *agentModelServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func (s *agentModelServer) last(t *testing.T) agentModelRequest {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) == 0 {
		t.Fatal("model server received no request")
	}
	return s.requests[len(s.requests)-1]
}

func agentChatResponse(content, finishReason string) string {
	raw, _ := json.Marshal(map[string]any{
		"model": "stub-model",
		"choices": []any{map[string]any{
			"finish_reason": finishReason,
			"message":       map[string]any{"content": content},
		}},
		"usage": map[string]any{"prompt_tokens": 3, "completion_tokens": 2},
	})
	return string(raw)
}

func agentReviewDecision(status, explanation string, refs ...string) string {
	decision := map[string]any{"status": status, "publicExplanation": explanation}
	if refs != nil {
		decision["evidenceRefs"] = refs
	}
	raw, _ := json.Marshal(decision)
	return agentChatResponse(string(raw), "stop")
}

func (f *agentCheckFixture) configureModel(t *testing.T, endpoint string) {
	t.Helper()
	ctx := context.Background()
	current, err := f.model.Configuration(ctx, f.workspaceID)
	if err != nil {
		t.Fatalf("read model configuration: %v", err)
	}
	_, err = f.model.Configure(ctx, f.workspaceID, current.Revision, []model.Config{{
		WorkspaceID: f.workspaceID, ConnectionID: "stub", Provider: "local", Protocol: "chat-completions",
		Endpoint: endpoint, Model: "stub-model",
	}}, map[string]string{"generate": "stub", "decide": "stub", "vision": "stub"})
	if err != nil {
		t.Fatalf("configure model: %v", err)
	}
}

func agentReviewEvidenceRefs(body map[string]any) []string {
	messages, _ := body["messages"].([]any)
	if len(messages) < 2 {
		return nil
	}
	user, _ := messages[1].(map[string]any)
	parts, _ := user["content"].([]any)
	if len(parts) == 0 {
		return nil
	}
	first, _ := parts[0].(map[string]any)
	text, _ := first["text"].(string)
	var entries []map[string]any
	if json.Unmarshal([]byte(text), &entries) != nil {
		return nil
	}
	var refs []string
	for _, entry := range entries {
		if ref, ok := entry["evidenceRef"].(string); ok && ref != "" {
			refs = append(refs, ref)
		}
	}
	return refs
}

func agentReviewScreenshotRef(body map[string]any) string {
	messages, _ := body["messages"].([]any)
	if len(messages) < 2 {
		return ""
	}
	user, _ := messages[1].(map[string]any)
	parts, _ := user["content"].([]any)
	if len(parts) == 0 {
		return ""
	}
	first, _ := parts[0].(map[string]any)
	text, _ := first["text"].(string)
	var entries []map[string]any
	if json.Unmarshal([]byte(text), &entries) != nil {
		return ""
	}
	for _, entry := range entries {
		if entry["kind"] == "screenshot" {
			ref, _ := entry["evidenceRef"].(string)
			return ref
		}
	}
	return ""
}

func requireAgentCheckResult(t *testing.T, outcome stepOutcome, status string) contracts.CheckResult {
	t.Helper()
	check, ok := outcome.Value.(contracts.CheckResult)
	if !ok {
		t.Fatalf("agent.check value is %T, want contracts.CheckResult", outcome.Value)
	}
	if err := contracts.Validate("CheckResult", check); err != nil {
		t.Fatalf("CheckResult rejected by contract schema: %v", err)
	}
	if check.Source != "visual" || check.Method != "model_review" || check.SourceStrength != "model-review" || check.Status != status {
		raw, _ := json.Marshal(check)
		t.Fatalf("unexpected agent check result: %s", raw)
	}
	if !check.Required {
		t.Fatal("agent check result must be required")
	}
	return check
}

func agentCheckParams() map[string]any {
	return map[string]any{"obligationId": "ob-agent", "expectation": "The checkout screen is visible"}
}

func TestModelReviewUnavailableCodeClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code string
		ok   bool
	}{
		{name: "nil", err: nil, ok: false},
		{name: "timeout", err: context.DeadlineExceeded, code: "MODEL_REQUEST_TIMEOUT", ok: true},
		{name: "wrapped timeout", err: errors.New("MODEL_REQUEST_TIMEOUT: detail"), code: "MODEL_REQUEST_TIMEOUT", ok: true},
		{name: "canceled", err: context.Canceled, code: "MODEL_REQUEST_CANCELED", ok: true},
		{name: "provider rejected", err: errors.New("MODEL_PROVIDER_REJECTED"), code: "MODEL_PROVIDER_REJECTED", ok: true},
		{name: "invalid response", err: errors.New("MODEL_RESPONSE_INVALID: payload"), code: "MODEL_RESPONSE_INVALID", ok: true},
		{name: "incomplete response", err: errors.New("MODEL_RESPONSE_INCOMPLETE"), code: "MODEL_RESPONSE_INCOMPLETE", ok: true},
		{name: "refused response", err: errors.New("MODEL_RESPONSE_REFUSED"), code: "MODEL_RESPONSE_REFUSED", ok: true},
		{name: "invalid model output", err: errors.New("MODEL_OUTPUT_INVALID"), code: "MODEL_OUTPUT_INVALID", ok: true},
		{name: "evidence policy", err: errors.New("MODEL_EVIDENCE_POLICY_DENIED"), code: "MODEL_EVIDENCE_POLICY_DENIED", ok: true},
		{name: "evidence kind", err: errors.New("MODEL_EVIDENCE_KIND_DENIED"), code: "MODEL_EVIDENCE_KIND_DENIED", ok: true},
		{name: "evidence scope", err: errors.New("MODEL_EVIDENCE_REF_OUT_OF_SCOPE"), code: "MODEL_EVIDENCE_REF_OUT_OF_SCOPE", ok: true},
		{name: "evidence invalid", err: errors.New("MODEL_EVIDENCE_INVALID"), code: "MODEL_EVIDENCE_INVALID", ok: true},
		{name: "assertion failure", err: errors.New("ASSERTION_FAILED: wrong screen"), code: "", ok: false},
		{name: "plain failure", err: errors.New("something else"), code: "", ok: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, ok := modelReviewUnavailableCode(tc.err)
			if ok != tc.ok || code != tc.code {
				t.Fatalf("modelReviewUnavailableCode(%v) = (%q, %v), want (%q, %v)", tc.err, code, ok, tc.code, tc.ok)
			}
		})
	}
}

func TestAgentCheckReturnsTypedGroundedResults(t *testing.T) {
	cases := []struct {
		name        string
		decision    func(shotRef string) string
		wantStatus  string
		wantErrCode string
		wantUnverif string
		wantRefs    bool
	}{
		{
			name: "pass cites supplied screenshot",
			decision: func(shotRef string) string {
				return agentReviewDecision("pass", "Submit is visible", shotRef)
			},
			wantStatus: "pass", wantRefs: true,
		},
		{
			name: "fail keeps typed check result",
			decision: func(shotRef string) string {
				return agentReviewDecision("fail", "Submit is missing", shotRef)
			},
			wantStatus: "fail", wantErrCode: "ASSERTION_FAILED", wantRefs: true,
		},
		{
			name: "unverified from model keeps cited refs",
			decision: func(shotRef string) string {
				return agentReviewDecision("unverified", "Screen is ambiguous", shotRef)
			},
			wantStatus: "unverified", wantUnverif: "Screen is ambiguous", wantRefs: true,
		},
		{
			name: "pass without citation downgrades to unverified",
			decision: func(string) string {
				return agentReviewDecision("pass", "Looks right")
			},
			wantStatus: "unverified", wantUnverif: "requires citing the supplied evidence ref",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := agentPublicRaw(t, contracts.Device{SessionID: "session-agent-check"})
			fixture := newAgentCheckFixture(t, raw)
			server := newAgentModelServer(t, func(body map[string]any) (int, string) {
				shotRef := agentReviewScreenshotRef(body)
				if shotRef == "" {
					return 500, `{"error":"missing screenshot ref"}`
				}
				return http.StatusOK, tc.decision(shotRef)
			})
			fixture.configureModel(t, server.server.URL)

			outcome := fixture.o.agentCheck(context.Background(), fixture.c, agentCheckParams())
			check := requireAgentCheckResult(t, outcome, tc.wantStatus)
			if check.ObligationID != "ob-agent" {
				t.Fatalf("obligationId = %q", check.ObligationID)
			}
			if tc.wantErrCode != "" {
				if !errs.HasCode(outcome.Err, tc.wantErrCode) {
					t.Fatalf("outcome error = %v, want %s", outcome.Err, tc.wantErrCode)
				}
			} else if outcome.Err != nil {
				t.Fatalf("unexpected outcome error: %v", outcome.Err)
			}
			if tc.wantStatus == "unverified" {
				if !strings.HasPrefix(outcome.Unverified, "ASSERTION_UNVERIFIED: ") {
					t.Fatalf("unverified reason = %q", outcome.Unverified)
				}
				if !strings.Contains(outcome.Unverified, tc.wantUnverif) {
					t.Fatalf("unverified reason = %q, want substring %q", outcome.Unverified, tc.wantUnverif)
				}
			} else if outcome.Unverified != "" {
				t.Fatalf("unexpected unverified state: %q", outcome.Unverified)
			}
			if tc.wantRefs {
				if len(check.EvidenceRefs) != 1 || check.EvidenceRefs[0] == "" {
					t.Fatalf("evidenceRefs = %#v, want the supplied screenshot ref", check.EvidenceRefs)
				}
			} else if len(check.EvidenceRefs) != 0 {
				t.Fatalf("uncited result must not carry refs: %#v", check.EvidenceRefs)
			}
			if outcome.Assertion == nil || outcome.Assertion.ID != "ob-agent" || !outcome.Assertion.ModelJudged {
				t.Fatalf("assertion = %#v", outcome.Assertion)
			}
			if outcome.Review == nil || outcome.Review.Failed {
				t.Fatalf("review = %#v", outcome.Review)
			}
			if server.count() != 1 {
				t.Fatalf("model calls = %d, want 1", server.count())
			}
			refs := agentReviewEvidenceRefs(server.last(t).body)
			if len(refs) < 2 {
				t.Fatalf("review prompt missing screenshot/tree references: %#v", refs)
			}
			if tc.wantStatus == "fail" {
				stepErr := fixture.c.recordStep(context.Background(), 1, "agent.check", time.Now(), outcome)
				if stepErr == nil {
					t.Fatal("recordStep returned nil for a failed agent.check")
				}
				if !errs.HasCode(stepErr, "ASSERTION_FAILED") || errs.Detail(stepErr) != "Submit is missing" {
					t.Fatalf("failed step error = %q, want ASSERTION_FAILED with explanation", stepErr)
				}
				var indexed interface{ StepIndex() int }
				if !errors.As(stepErr, &indexed) || indexed.StepIndex() != 1 {
					t.Fatalf("failed step error = %v, want step index 1", stepErr)
				}
				var carrier interface{ OutcomeData() any }
				if !errors.As(stepErr, &carrier) {
					t.Fatal("failed agent.check lost the typed CheckResult on the error path")
				}
				carried := requireAgentCheckResult(t, stepOutcome{Value: carrier.OutcomeData()}, "fail")
				if carried.ObligationID != check.ObligationID ||
					strings.Join(carried.EvidenceRefs, "\x00") != strings.Join(check.EvidenceRefs, "\x00") {
					t.Fatalf("carried failed CheckResult = %#v, want %#v", carried, check)
				}
				steps, err := rundir.ReadAttemptSteps(fixture.run, rundir.CellResult{CaseID: fixture.c.cell.CaseID(), DeviceID: fixture.c.cell.DeviceID(), Attempt: 1})
				if err != nil {
					t.Fatalf("read failed steps: %v", err)
				}
				if len(steps) != 1 {
					t.Fatalf("steps = %d, want 1", len(steps))
				}
				step := steps[0]
				if step.Status != rundir.StatusFailed || step.Error != "ASSERTION_FAILED: Submit is missing" {
					t.Fatalf("failed step = %#v", step)
				}
				if step.Assertion == nil || step.Assertion.ID != "ob-agent" || step.Assertion.Kind != "model" ||
					!step.Assertion.ModelJudged || step.Assertion.Actual != "fail: Submit is missing" {
					t.Fatalf("failed model assertion = %#v", step.Assertion)
				}
				if step.Screenshot == "" || step.Tree == "" || step.EvidenceError != "" {
					t.Fatalf("failed assertion evidence = screenshot %q, tree %q, error %q", step.Screenshot, step.Tree, step.EvidenceError)
				}
				for _, name := range []string{step.Screenshot, step.Tree} {
					if _, err := os.Stat(filepath.Join(fixture.run.Dir(), name)); err != nil {
						t.Fatalf("failed assertion evidence %q not archived: %v", name, err)
					}
				}
				if fixture.run.Record().EvidenceIncomplete {
					t.Fatal("ordinary failed assertion marked evidence incomplete")
				}
			}
		})
	}
}

func TestAgentCheckBoundReviewUsesStoredScreenshot(t *testing.T) {
	raw := agentPublicRaw(t, contracts.Device{SessionID: "session-agent-check"})
	fixture := newAgentCheckFixture(t, raw)
	observed, err := fixture.c.recordObservation(raw, time.Now())
	if err != nil {
		t.Fatalf("record observation: %v", err)
	}
	server := newAgentModelServer(t, func(body map[string]any) (int, string) {
		return http.StatusOK, agentReviewDecision("pass", "matches", observed.ScreenshotRef)
	})
	fixture.configureModel(t, server.server.URL)
	params := agentCheckParams()
	params["observationId"] = observed.ObsID

	outcome := fixture.o.agentCheck(context.Background(), fixture.c, params)
	check := requireAgentCheckResult(t, outcome, "pass")
	if outcome.Err != nil || outcome.Unverified != "" {
		t.Fatalf("bound review outcome: err=%v unverified=%q", outcome.Err, outcome.Unverified)
	}
	if len(check.EvidenceRefs) != 1 || check.EvidenceRefs[0] != observed.ScreenshotRef {
		t.Fatalf("evidenceRefs = %#v, want %q", check.EvidenceRefs, observed.ScreenshotRef)
	}
	if fixture.provider.callCount() != 0 {
		t.Fatalf("bound review recaptured the screen %d times", fixture.provider.callCount())
	}
	if server.count() != 1 {
		t.Fatalf("model calls = %d, want 1", server.count())
	}
	refs := agentReviewEvidenceRefs(server.last(t).body)
	foundScreenshot, foundTree := false, false
	for _, ref := range refs {
		if ref == observed.ScreenshotRef {
			foundScreenshot = true
		}
		if ref == observed.TreeRef {
			foundTree = true
		}
	}
	if !foundScreenshot || !foundTree {
		t.Fatalf("bound review refs = %#v, want screenshot %q and tree %q", refs, observed.ScreenshotRef, observed.TreeRef)
	}
}

func TestAgentCheckProtectedScreenBlocksEvidenceAndModel(t *testing.T) {
	cases := []struct {
		name       string
		protection string
		editable   bool
	}{
		{name: "protected", protection: "protected", editable: true},
		{name: "unknown", protection: "unknown", editable: true},
		{name: "missing input policy", protection: "", editable: true},
		{name: "protected without editable flag", protection: "protected", editable: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			device := contracts.Device{SessionID: "session-agent-check"}
			raw := agentProtectedRaw(t, device, tc.protection, tc.editable)
			fixture := newAgentCheckFixture(t, raw)
			server := newAgentModelServer(t, func(map[string]any) (int, string) {
				return http.StatusOK, agentReviewDecision("pass", "should not be called")
			})
			fixture.configureModel(t, server.server.URL)

			outcome := fixture.o.agentCheck(context.Background(), fixture.c, agentCheckParams())
			if outcome.Err != nil {
				t.Fatalf("protected screen must stay unverified, got error %v", outcome.Err)
			}
			if outcome.Unverified != "AGENT_PROTECTED_SCREEN" {
				t.Fatalf("unverified reason = %q, want AGENT_PROTECTED_SCREEN", outcome.Unverified)
			}
			check := requireAgentCheckResult(t, outcome, "unverified")
			if check.ObligationID != "ob-agent" {
				t.Fatalf("obligationId = %q", check.ObligationID)
			}
			if outcome.Assertion == nil || outcome.Assertion.Actual != "protected input" {
				t.Fatalf("assertion = %#v", outcome.Assertion)
			}
			if outcome.Review != nil {
				t.Fatalf("protected screen started a model review: %#v", outcome.Review)
			}
			if fixture.provider.callCount() != 1 {
				t.Fatalf("provider calls = %d, want 1 capture", fixture.provider.callCount())
			}
			if server.count() != 0 {
				t.Fatalf("model calls = %d, want 0", server.count())
			}
			if _, published := fixture.o.latestRunObservation(fixture.device.DeviceID); published {
				t.Fatal("protected screen was published to Studio")
			}
			if len(fixture.c.observations) != 0 {
				t.Fatalf("protected observation stored: %#v", fixture.c.observations)
			}
			entries, err := os.ReadDir(filepath.Join(fixture.db.Root, "evidence"))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("protected capture wrote evidence files: %v", entries)
			}

			if err := fixture.c.recordStep(context.Background(), 1, "agent.check", time.Now(), outcome); err != nil {
				t.Fatalf("record protected step: %v", err)
			}
			if fixture.provider.callCount() != 1 {
				t.Fatalf("recordStep recaptured the protected screen: provider calls=%d", fixture.provider.callCount())
			}
			if _, published := fixture.o.latestRunObservation(fixture.device.DeviceID); published {
				t.Fatal("recordStep published protected screen to Studio")
			}
			if server.count() != 0 {
				t.Fatalf("recordStep triggered model calls=%d", server.count())
			}
			assertProtectedStepRecordedWithoutGap(t, fixture)
			assertNoProtectedArtifacts(t, fixture, agentCheckTestSecret)
		})
	}
}

func assertProtectedStepRecordedWithoutGap(t *testing.T, fixture *agentCheckFixture) {
	t.Helper()
	if fixture.run.Record().EvidenceIncomplete {
		t.Fatal("protected refusal marked the run evidence incomplete")
	}
	steps, err := rundir.ReadAttemptSteps(fixture.run, rundir.CellResult{CaseID: fixture.c.cell.CaseID(), DeviceID: fixture.c.cell.DeviceID(), Attempt: 1})
	if err != nil {
		t.Fatalf("read protected steps: %v", err)
	}
	if len(steps) != 1 {
		t.Fatalf("protected steps = %d, want 1", len(steps))
	}
	step := steps[0]
	if step.Status != rundir.StatusUnverified || step.Error != "AGENT_PROTECTED_SCREEN" {
		t.Fatalf("protected step = %#v", step)
	}
	if step.Screenshot != "" || step.Tree != "" || step.EvidenceError != "" || step.EvidenceTiming != nil {
		t.Fatalf("protected refusal recorded evidence metadata: %#v", step)
	}
	if step.Assertion == nil || !step.Assertion.ModelJudged || step.Assertion.Actual != "protected input" {
		t.Fatalf("protected assertion = %#v", step.Assertion)
	}
}

func assertNoProtectedArtifacts(t *testing.T, fixture *agentCheckFixture, secret string) {
	t.Helper()
	err := filepath.WalkDir(fixture.run.Dir(), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if strings.Contains(string(raw), secret) {
			t.Errorf("protected bytes leaked into %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk run directory: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(fixture.db.Root, "evidence"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("protected screen left evidence files: %v", entries)
	}
}

func TestAgentCheckBoundProtectedObservationDoesNotCapture(t *testing.T) {
	device := contracts.Device{SessionID: "session-agent-check"}
	raw := agentProtectedRaw(t, device, "protected", true)
	fixture := newAgentCheckFixture(t, agentPublicRaw(t, device))
	fixture.c.observations["obs-protected"] = contracts.Observation{
		ObsID: "obs-protected", Tree: raw.Tree, ScreenshotRef: "ev_should_not_be_read",
	}
	server := newAgentModelServer(t, func(map[string]any) (int, string) {
		return http.StatusOK, agentReviewDecision("pass", "should not be called")
	})
	fixture.configureModel(t, server.server.URL)
	params := agentCheckParams()
	params["observationId"] = "obs-protected"

	outcome := fixture.o.agentCheck(context.Background(), fixture.c, params)
	if outcome.Err != nil || outcome.Unverified != "AGENT_PROTECTED_SCREEN" {
		t.Fatalf("bound protected outcome: err=%v unverified=%q", outcome.Err, outcome.Unverified)
	}
	requireAgentCheckResult(t, outcome, "unverified")
	if fixture.provider.callCount() != 0 || server.count() != 0 {
		t.Fatalf("bound protected review performed provider=%d model=%d calls", fixture.provider.callCount(), server.count())
	}
	entries, err := os.ReadDir(filepath.Join(fixture.db.Root, "evidence"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("bound protected review wrote evidence files: %v", entries)
	}
	if err := fixture.c.recordStep(context.Background(), 1, "agent.check", time.Now(), outcome); err != nil {
		t.Fatalf("record bound protected step: %v", err)
	}
	if fixture.provider.callCount() != 0 {
		t.Fatalf("bound protected recordStep recaptured the screen")
	}
	assertProtectedStepRecordedWithoutGap(t, fixture)
}

func TestAgentCheckPreservesProtocolFailuresAsUnverified(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		payload   string
		code      string
		callError bool
	}{
		{name: "invalid envelope", status: 200, payload: `{`, code: "MODEL_RESPONSE_INVALID", callError: true},
		{name: "incomplete response", status: 200, payload: agentChatResponse("{}", "length"), code: "MODEL_RESPONSE_INCOMPLETE", callError: true},
		{name: "refused response", status: 200, payload: agentChatResponse("{}", "content_filter"), code: "MODEL_RESPONSE_REFUSED", callError: true},
		{name: "empty response", status: 200, payload: agentChatResponse("   ", "stop"), code: "MODEL_RESPONSE_EMPTY", callError: true},
		{name: "invalid model output", status: 200, payload: agentChatResponse("not-json", "stop"), code: "MODEL_OUTPUT_INVALID"},
		{
			name: "out of scope evidence ref", status: 200,
			payload: agentReviewDecision("pass", "ok", "ev_outside"),
			code:    "MODEL_EVIDENCE_REF_OUT_OF_SCOPE",
		},
		{name: "provider rejected", status: 503, payload: `{"error":"busy"}`, code: "MODEL_PROVIDER_REJECTED", callError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := agentPublicRaw(t, contracts.Device{SessionID: "session-agent-check"})
			fixture := newAgentCheckFixture(t, raw)
			server := newAgentModelServer(t, func(map[string]any) (int, string) {
				return tc.status, tc.payload
			})
			fixture.configureModel(t, server.server.URL)

			outcome := fixture.o.agentCheck(context.Background(), fixture.c, agentCheckParams())
			if outcome.Err != nil {
				t.Fatalf("protocol failure became a hard failure: %v", outcome.Err)
			}
			if outcome.Unverified != tc.code {
				t.Fatalf("unverified reason = %q, want %q", outcome.Unverified, tc.code)
			}
			requireAgentCheckResult(t, outcome, "unverified")
			if outcome.Assertion == nil || !strings.Contains(outcome.Assertion.Actual, "model review unavailable") {
				t.Fatalf("assertion actual = %#v", outcome.Assertion)
			}
			if outcome.Review == nil || !outcome.Review.Failed {
				t.Fatalf("review timing must record the failed model call: %#v", outcome.Review)
			}
			if len(outcome.Review.ModelCalls) != 1 {
				t.Fatalf("model call metadata = %#v, want 1 call", outcome.Review.ModelCalls)
			}
			if tc.callError && outcome.Review.ModelCalls[0]["errorCode"] != tc.code {
				t.Fatalf("model call metadata = %#v, want errorCode %s", outcome.Review.ModelCalls, tc.code)
			}
		})
	}
}

func TestAgentCheckModelUnavailableIsTypedUnverified(t *testing.T) {
	t.Run("gateway unavailable", func(t *testing.T) {
		raw := agentPublicRaw(t, contracts.Device{SessionID: "session-agent-check"})
		fixture := newAgentCheckFixture(t, raw)
		fixture.o.SetModel(nil)
		outcome := fixture.o.agentCheck(context.Background(), fixture.c, agentCheckParams())
		if outcome.Err != nil || outcome.Unverified != "MODEL_GATEWAY_UNAVAILABLE" {
			t.Fatalf("outcome: err=%v unverified=%q", outcome.Err, outcome.Unverified)
		}
		requireAgentCheckResult(t, outcome, "unverified")
		if fixture.provider.callCount() != 1 {
			t.Fatalf("provider calls = %d, want 1", fixture.provider.callCount())
		}
	})
	t.Run("vision role not configured", func(t *testing.T) {
		raw := agentPublicRaw(t, contracts.Device{SessionID: "session-agent-check"})
		fixture := newAgentCheckFixture(t, raw)
		outcome := fixture.o.agentCheck(context.Background(), fixture.c, agentCheckParams())
		if outcome.Err != nil || outcome.Unverified != "MODEL_CAPABILITY_NOT_CONFIGURED" {
			t.Fatalf("outcome: err=%v unverified=%q", outcome.Err, outcome.Unverified)
		}
		requireAgentCheckResult(t, outcome, "unverified")
		if outcome.Assertion == nil || !strings.Contains(outcome.Assertion.Actual, "model unavailable") {
			t.Fatalf("assertion = %#v", outcome.Assertion)
		}
	})
}

func TestAgentCheckProtectedProviderErrorDoesNotPublish(t *testing.T) {
	device := contracts.Device{SessionID: "session-agent-check"}
	fixture := newAgentCheckFixture(t, agentProtectedRaw(t, device, "protected", true))
	fixture.provider.err = errors.New("capture failed")
	outcome := fixture.o.agentCheck(context.Background(), fixture.c, agentCheckParams())
	if outcome.Err != nil || outcome.Unverified != "AGENT_PROTECTED_SCREEN" {
		t.Fatalf("protected error outcome: err=%v unverified=%q", outcome.Err, outcome.Unverified)
	}
	requireAgentCheckResult(t, outcome, "unverified")
	if fixture.provider.callCount() != 1 {
		t.Fatalf("provider calls = %d, want 1", fixture.provider.callCount())
	}
	if _, published := fixture.o.latestRunObservation(fixture.device.DeviceID); published {
		t.Fatal("protected error published evidence")
	}
}
