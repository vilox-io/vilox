package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/appsdk"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"sort"
	"sync"
	"time"
)

type Orchestrator struct {
	SDK              *appsdk.Manager
	Store            *store.Store
	Authority        *authority.Authority
	Auth             *authz.Auth
	Evidence         *evidence.Store
	Net              *netplane.Netplane
	Workers          *workersup.Supervisor
	Model            *model.Gateway
	RebindRunSession func(context.Context, contracts.Run, string) error
	mu               sync.Mutex
	runMu            sync.Mutex
	active           map[string]managedRun
	deviceGates      map[runDeviceKey]*runDeviceGate
	closingRuns      map[string]managedRun
	closing          bool
	drained          chan struct{}
	shutdownOnce     sync.Once
	shutdownDone     chan struct{}
	shutdownErr      error
	deviceExecutions map[string]*deviceExecution
	attemptLocks     sync.Map
	attemptOps       sync.Map
	assignmentWake   sync.Map
	assignmentLanes  sync.Map
	stepTraces       sync.Map
	modelSessions    sync.Map
	agentActions     sync.Map
	hostDecisions    sync.Map
	debug            debugState
}

type agentModelSession struct {
	config  model.Config
	session *model.Session
	err     error
}

// SetModel wires the single Engine model gateway after construction. Keeping
// this explicit prevents worker code from creating an out-of-band provider.
func (o *Orchestrator) SetModel(g *model.Gateway) { o.Model = g }

func (o *Orchestrator) agentModel(ctx context.Context, workspace, attemptID string) (model.Config, *model.Session, error) {
	return o.agentModelCapability(ctx, workspace, attemptID, "generate")
}

func (o *Orchestrator) agentModelCapability(ctx context.Context, workspace, attemptID, role string) (model.Config, *model.Session, error) {
	if o.Model == nil {
		return model.Config{}, nil, errors.New("MODEL_GATEWAY_UNAVAILABLE")
	}
	key := attemptID + ":" + role
	if current, ok := o.modelSessions.Load(key); ok {
		entry := current.(agentModelSession)
		return entry.config, entry.session, entry.err
	}
	config, session, err := o.Model.Start(ctx, workspace, role)
	if err != nil {
		return model.Config{}, nil, err
	}
	actual, loaded := o.modelSessions.LoadOrStore(key, agentModelSession{config: config, session: session})
	if loaded {
		entry := actual.(agentModelSession)
		return entry.config, entry.session, entry.err
	}
	return config, session, nil
}

func (o *Orchestrator) clearAgentModel(attemptID string) {
	for _, capability := range []string{model.GenerateCapability, model.DecideCapability, model.VisionCapability, model.ReadTextCapability} {
		o.modelSessions.Delete(attemptID + ":" + capability)
	}
	o.agentActions.Delete(attemptID)
}

func New(s *store.Store, a *authority.Authority, auth *authz.Auth, e *evidence.Store, n *netplane.Netplane, w *workersup.Supervisor) *Orchestrator {
	o := &Orchestrator{Store: s, Authority: a, Auth: auth, Evidence: e, Net: n, Workers: w, active: map[string]managedRun{}, deviceExecutions: map[string]*deviceExecution{}}
	n.RunCaptureSourceRetirement = o.closeRunCaptureSource
	return o
}
func (o *Orchestrator) Workspace(ctx context.Context, id string) (contracts.Workspace, error) {
	var w contracts.Workspace
	_, e := o.Store.Get(ctx, "workspace", id, &w)
	return w, e
}
func (o *Orchestrator) SaveDraft(ctx context.Context, workspace, id, title, source, kind string, mockScopes map[string]any, expectedRevision *int64) (map[string]any, error) {
	return o.saveDraft(ctx, workspace, id, title, source, kind, mockScopes, expectedRevision, nil)
}

// Both manual edits and model proposals publish a complete draft in one CAS
// transaction. A planner must supply the revision read before its model call.
func (o *Orchestrator) saveDraft(ctx context.Context, workspace, id, title, source, kind string, mockScopes map[string]any, expectedRevision *int64, metadata map[string]any) (map[string]any, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	d, err := o.buildDraftLocked(ctx, workspace, id, title, source, kind, mockScopes, expectedRevision, metadata)
	if err != nil {
		return nil, err
	}
	if err := o.Store.Batch(ctx, []store.Doc{{Kind: "case_draft", ID: d["caseId"].(string), Workspace: workspace, Value: d, Expected: expectedRevision, CreateOnly: id == ""}}, "case.draft_saved", d["caseId"].(string), nil); err != nil {
		return nil, err
	}
	return d, nil
}

// The caller holds o.mu. Building a validated draft has no publication side
// effect, so exploration can commit it with the sealed producing Attempt.
func (o *Orchestrator) buildDraftLocked(ctx context.Context, workspace, id, title, source, kind string, mockScopes map[string]any, expectedRevision *int64, metadata map[string]any) (map[string]any, error) {
	creating := id == ""
	if creating && expectedRevision != nil || !creating && (expectedRevision == nil || *expectedRevision < 1) {
		return nil, errors.New("CASE_DRAFT_REVISION_REQUIRED")
	}
	if id == "" {
		id = store.ID("case")
	}
	if err := o.caseWorkspace(ctx, workspace, id); err != nil {
		return nil, err
	}
	d := map[string]any{"caseId": id, "workspaceId": workspace, "title": title, "source": source, "sourceKind": kind, "draft": true, "updatedAt": store.Now(), "revision": int64(1), "documentRefs": []string{}}
	var existing map[string]any
	var existingRevision int64
	if revision, err := o.Store.Get(ctx, "case_draft", id, &existing); err == nil {
		if creating || existing["workspaceId"] != workspace {
			return nil, errors.New("FORBIDDEN")
		}
		if revision != *expectedRevision {
			return nil, store.ErrConflict
		}
		if revision >= 9007199254740991 {
			return nil, errors.New("CASE_DRAFT_REVISION_LIMIT")
		}
		d["revision"] = revision + 1
		existingRevision = revision
		oldSource, _ := existing["source"].(string)
		if mockScopes == nil && existing["mockScopes"] != nil {
			var ok bool
			mockScopes, ok = existing["mockScopes"].(map[string]any)
			if !ok {
				return nil, errors.New("MOCK_SCOPE_INVALID")
			}
		}
		// Task provenance survives source edits independently of the model's
		// explanation and planning snapshot. New planner metadata replaces it.
		for _, key := range []string{"documentRefs", "goal"} {
			if value, ok := existing[key]; ok && value != nil {
				d[key] = value
			}
		}
		if oldSource == source {
			for _, key := range []string{"expected", "userPath", "contextDigest", "contextRefs", "publicExplanation"} {
				if value, ok := existing[key]; ok {
					d[key] = value
				}
			}
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	} else if !creating {
		return nil, err
	}
	if err := validateMockScopes(ctx, mockScopes); err != nil {
		return nil, err
	}
	if mockScopes == nil {
		mockScopes = map[string]any{}
	}
	d["mockScopes"] = mockScopes
	for key, value := range metadata {
		d[key] = value
	}
	// Origin describes the revision actually recorded by an exploration. Later
	// edits and model proposals neither rerun that exploration nor replace it.
	if origin, ok := existing["explorationOrigin"]; ok {
		d["explorationOrigin"] = origin
	}
	accepted, err := o.acceptedBaselineForDraft(ctx, workspace, id, existingRevision, existing)
	if err != nil {
		return nil, err
	}
	if err := recomputeDraftIteration(existing, d, accepted); err != nil {
		return nil, err
	}
	if err := contracts.Validate("CaseDraft", d); err != nil {
		return nil, err
	}
	return d, nil
}

func (o *Orchestrator) Drafts(ctx context.Context, workspace string) ([]map[string]any, error) {
	rows, err := o.Store.List(ctx, "case_draft", workspace)
	if err != nil {
		return nil, err
	}
	drafts := []map[string]any{}
	for _, raw := range rows {
		var row struct {
			CaseID   string
			Revision int64
		}
		if err := contracts.DecodeJSON(raw, &row); err != nil {
			return nil, err
		}
		_, draft, _, err := o.readCollectionDraft(ctx, workspace, row.CaseID, row.Revision)
		if err != nil {
			return nil, err
		}
		drafts = append(drafts, draft)
	}
	return drafts, nil
}

// Freeze binds a reviewed draft revision or a standalone immutable collection.
// A draft guard and its new frozen version commit together, after collection.
func (o *Orchestrator) Freeze(ctx context.Context, workspace, caseID, collectionID string, expectedRevision *int64, project string) (contracts.CaseVersion, error) {
	var def workersup.Definition
	var guard *store.Doc
	var sourceDraft json.RawMessage
	kind, title := "typescript", ""
	if caseID == "" && project != "" {
		return contracts.CaseVersion{}, errors.New("FROZEN_PROJECT_SELECTION_NOT_ALLOWED")
	}
	if caseID != "" {
		if expectedRevision == nil || *expectedRevision < 1 {
			return contracts.CaseVersion{}, errors.New("CASE_DRAFT_REVISION_REQUIRED")
		}
		draft, snapshot, actual, err := o.readCollectionDraft(ctx, workspace, caseID, *expectedRevision)
		if err != nil {
			return contracts.CaseVersion{}, err
		}
		title, kind = draft.Title, draft.SourceKind
		guard = &store.Doc{Kind: "case_draft", ID: caseID, Workspace: workspace, Expected: &actual, ReadOnly: true}
		if collectionID != "" {
			return contracts.CaseVersion{}, errors.New("DRAFT_COLLECTION_NOT_ALLOWED")
		}
		collected, err := o.collectDraftDefinition(ctx, workspace, caseID, actual, project)
		if err != nil {
			return contracts.CaseVersion{}, err
		}
		def = collected.definition
		sourceDraft, err = marshalSourceDraft(snapshot)
		if err != nil {
			return contracts.CaseVersion{}, err
		}
	} else {
		if expectedRevision != nil || collectionID == "" {
			return contracts.CaseVersion{}, errors.New("CASE_COLLECTION_REQUIRED")
		}
		if _, err := o.Store.GetInWorkspace(ctx, "definition", collectionID, workspace, &def); err != nil {
			return contracts.CaseVersion{}, err
		}
		caseID = store.ID("case")
	}
	if collectionID != "" && def.DefinitionHash != collectionID {
		return contracts.CaseVersion{}, errors.New("DEFINITION_IDENTITY_MISMATCH")
	}
	if title == "" && len(def.Manifest) > 0 {
		title = def.Manifest[0].Title
	}
	if err := o.validateDefinition(ctx, def, "draft"); err != nil {
		return contracts.CaseVersion{}, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.caseWorkspace(ctx, workspace, caseID); err != nil {
		return contracts.CaseVersion{}, err
	}
	versions, err := o.caseVersionSnapshots(ctx, workspace, caseID)
	if err != nil {
		return contracts.CaseVersion{}, err
	}
	version := int64(1)
	for _, prior := range versions {
		number, _ := contracts.JSONInteger(prior["version"])
		if number >= version {
			version = number + 1
		}
		if len(sourceDraft) > 0 && prior["sourceDraft"] != nil {
			candidate, _ := iterationObject(sourceDraft)
			accepted, _ := iterationObject(prior["sourceDraft"])
			if sameVerificationSnapshot(candidate["revision"], accepted["revision"]) && !sameVerificationSnapshot(candidate, accepted) {
				return contracts.CaseVersion{}, errors.New("CASE_ACCEPTED_BASELINE_CONFLICT")
			}
		}
	}
	for _, test := range def.Manifest {
		if test.Options.Reset["ios"] == "app-data" {
			return contracts.CaseVersion{}, errors.New("iOS does not support reset.app-data; declare reinstall")
		}
	}
	frozen := contracts.CaseVersion{CaseID: caseID, Version: version, WorkspaceID: workspace, Title: title, DefinitionHash: def.DefinitionHash, FrozenAt: store.Now(), SourceKind: kind, Draft: false, SourceDraft: sourceDraft}
	if err := contracts.Validate("CaseVersion", frozen); err != nil {
		return contracts.CaseVersion{}, err
	}
	docs := []store.Doc{{Kind: "case_version", ID: fmt.Sprintf("%s:%d", caseID, version), Workspace: workspace, Value: frozen, CreateOnly: true}}
	if guard != nil {
		docs = append(docs, *guard)
	}
	return frozen, o.Store.Batch(ctx, docs, "case.frozen", caseID, nil)
}

// Recollection can change JSON object insertion order without changing any
// author content. Validate both immutable envelopes, then compare their full
// canonical payloads. The selected original DefinitionHash is never rewritten.
func (o *Orchestrator) sameCollectedDefinition(ctx context.Context, original, collected workersup.Definition) (bool, error) {
	for _, definition := range []workersup.Definition{original, collected} {
		if err := o.validateDefinition(ctx, definition, "draft"); err != nil {
			return false, err
		}
	}
	if original.WorkspaceID != collected.WorkspaceID || !sameVerificationSnapshot(original.Config, collected.Config) || !sameVerificationSnapshot(original.Manifest, collected.Manifest) {
		return false, nil
	}
	snapshots := []map[string]any{}
	for _, definition := range []workersup.Definition{original, collected} {
		raw, err := os.ReadFile(definition.SnapshotPath)
		if err != nil {
			return false, err
		}
		if workersup.Hash(raw) != definition.SnapshotHash {
			return false, errors.New("DEFINITION_MISMATCH")
		}
		_, err = workersup.VerifySnapshot(raw)
		if err != nil {
			return false, err
		}
		var snapshot map[string]any
		if err = contracts.DecodeJSON(raw, &snapshot); err != nil {
			return false, err
		}
		delete(snapshot, "hash")
		snapshots = append(snapshots, snapshot)
	}
	return sameVerificationSnapshot(snapshots[0], snapshots[1]), nil
}

type StartOptions struct {
	CoverageTargets []contracts.RunCoverageTarget
	AllowFlaky      bool
	NetworkSessions map[string]string
	Debug           bool
	SourceRunID     string
}

func (o *Orchestrator) Start(ctx context.Context, workspace, definition string, devices []string, kind string, options StartOptions) (contracts.Run, error) {
	return o.startRun(ctx, workspace, definition, devices, kind, options, nil)
}

func (o *Orchestrator) startRun(ctx context.Context, workspace, definition string, devices []string, kind string, options StartOptions, admission *runAdmission) (contracts.Run, error) {
	networkSessions := maps.Clone(options.NetworkSessions)
	runID := store.ID("run")
	ctx, runCtx, finishRun, err := o.admitRun(ctx, workspace, runID)
	if err != nil {
		return contracts.Run{}, err
	}
	launched := false
	defer func() {
		if !launched {
			finishRun()
		}
	}()
	if err := o.Store.DispatchError(); err != nil {
		return contracts.Run{}, err
	}
	if options.SourceRunID != "" {
		var source map[string]any
		if _, err := o.Store.Get(ctx, "report", options.SourceRunID, &source); err != nil {
			return contracts.Run{}, err
		}
		if source["workspaceId"] != workspace {
			return contracts.Run{}, errors.New("FORBIDDEN")
		}
		if _, err := verifiedReport(workspace, options.SourceRunID, source); err != nil {
			return contracts.Run{}, err
		}
	}

	if err := validateCoverageTargets(options.CoverageTargets); err != nil {
		return contracts.Run{}, err
	}
	seen := map[string]bool{}
	for _, d := range devices {
		if seen[d] {
			return contracts.Run{}, errors.New("DUPLICATE_DEVICE")
		}
		seen[d] = true
	}
	var def workersup.Definition
	if _, e := o.Store.Get(ctx, "definition", definition, &def); e != nil {
		return contracts.Run{}, e
	}
	if def.WorkspaceID != workspace {
		return contracts.Run{}, errors.New("FORBIDDEN")
	}
	if e := o.validateDefinition(ctx, def, kind); e != nil {
		return contracts.Run{}, e
	}

	if e := o.validateDeviceAdmission(ctx, def, devices, networkSessions); e != nil {
		return contracts.Run{}, e
	}
	r := contracts.Run{RunID: runID, WorkspaceID: workspace, DefinitionHash: definition, DeviceIDs: append([]string{}, devices...), Kind: kind, Lifecycle: "queued", AttemptIDs: []string{}, CreatedAt: store.Now(), AllowFlaky: options.AllowFlaky, Debug: options.Debug, SourceRunID: options.SourceRunID, NetworkSessions: networkSessions, Cleanup: []contracts.ResourceClosure{}, CoverageTargets: append([]contracts.RunCoverageTarget{}, options.CoverageTargets...), Assignments: []contracts.RunCellAssignment{}}
	plan, e := makeRunPlan(r, def)
	if e != nil {
		return contracts.Run{}, e
	}
	targets := map[string]contracts.Device{}
	guards := []store.Doc{}
	snapshots := []store.Doc{}
	for _, id := range devices {
		device, guard, err := o.assignmentDevice(ctx, r, id)
		if err != nil {
			return contracts.Run{}, err
		}
		targets[id] = device
		snapshots = append(snapshots, selectionDeviceSnapshotDocument(r, device))
		guards = append(guards, guard)
	}
	r.Assignments, e = initialRunAssignments(plan, devices, targets)
	if e != nil {
		return contracts.Run{}, e
	}
	needs := map[string]bool{}
	for i, cell := range plan.Cells {
		if cell.NetworkRequired && r.Assignments[i].DeviceID != "" {
			needs[r.Assignments[i].DeviceID] = true
		}
	}
	r.NetworkSessions, e = o.requireNetworkSessions(devices, networkSessions, needs)
	if e != nil {
		return contracts.Run{}, e
	}
	docs := []store.Doc{{Kind: "run", ID: r.RunID, Workspace: workspace, Value: r, CreateOnly: true}, {Kind: "run_plan", ID: r.RunID, Workspace: workspace, Value: plan, CreateOnly: true}, {Kind: "run_native_scope", ID: r.RunID, Workspace: workspace, Value: emptyNativeScope(r), CreateOnly: true}}
	docs = append(docs, snapshots...)
	docs = append(docs, guards...)
	if admission != nil {
		linked, err := o.runAdmissionDocuments(ctx, r, *admission)
		if err != nil {
			return contracts.Run{}, err
		}
		docs = append(docs, linked...)
	}
	if e = o.Store.Batch(ctx, docs, "run.queued", r.RunID, nil); e != nil {
		return r, e
	}
	launched = true
	go func() {
		defer finishRun()
		o.execute(runCtx, r, def)
	}()
	result := r
	result.NetworkSessions = maps.Clone(r.NetworkSessions)
	return result, nil
}
func (o *Orchestrator) Status(ctx context.Context, workspace, id string) (contracts.Run, error) {
	run, _, err := o.storedRun(ctx, workspace, id)
	return run, err
}

func (o *Orchestrator) Cancel(ctx context.Context, workspace, id string) (contracts.Run, error) {
	current, err := o.Status(ctx, workspace, id)
	if err != nil {
		return current, err
	}
	if current.SealedAt != "" {
		return current, o.closeSealedRunResources(ctx, current)
	}
	r, err := o.transitionRun(ctx, workspace, id, lifecycle.RunEvent{Kind: "cancel"})
	if err != nil || r.SealedAt != "" {
		return r, err
	}
	o.StopDebugRun(id)
	o.notifyAssignments(id)
	o.runMu.Lock()
	active, exists := o.active[id]
	o.runMu.Unlock()
	if exists {
		active.cancel(context.Canceled)
	}
	for _, device := range r.DeviceIDs {
		o.stopOwnedDevice(ctx, r, device)
	}
	return r, nil
}
func (o *Orchestrator) execute(ctx context.Context, r contracts.Run, def workersup.Definition) {
	workspace := r.WorkspaceID
	plan, err := o.runPlan(context.Background(), r)
	if err != nil {
		o.reportSealFailed(r, fmt.Errorf("read execution plan: %w", err))
		return
	}
	final := []contracts.Verdict{}
	cleanupFailures := []contracts.ResourceClosure{}
	finish := func() {
		// Every acquired device is finalized by its own lane. This barrier only
		// gathers authoritative closure records and the fixed result matrix.
		latest, readErr := o.Status(context.Background(), workspace, r.RunID)
		if readErr != nil {
			o.reportSealFailed(r, readErr)
			return
		}
		r = latest
		cleanup := o.closeRunDevices(context.Background(), r, nil)
		known := map[string]bool{}
		for _, resource := range cleanup {
			known[resource.ResourceID] = true
		}
		for _, failure := range cleanupFailures {
			if !known[failure.ResourceID] {
				cleanup = append(cleanup, failure)
				known[failure.ResourceID] = true
			}
		}
		o.mu.Lock()
		current, revision, err := o.storedRun(context.Background(), workspace, r.RunID)
		if err == nil {
			// The resource ledger supersedes earlier snapshots for the same owners.
			for _, previous := range current.Cleanup {
				if !known[previous.ResourceID] {
					cleanup = append(cleanup, previous)
					known[previous.ResourceID] = true
				}
			}
			current.Cleanup = cleanup
			if runCleanupUnresolved(current.Cleanup) {
				final = append(final, contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"run_critical_cleanup_unresolved"}, Flags: []string{}})
			}
			if len(final) > 0 {
				current.Verdict = Aggregate(final)
			}
			o.StopDebugRun(current.RunID)
			parked := false
			if errors.Is(context.Cause(ctx), ErrStopping) {
				parked, err = o.parkRunForEngineStop(context.Background(), current, revision)
			}
			if err == nil && !parked {
				if len(final) == 0 {
					// The report reduces the original sealed attempts and the
					// current closure ledger. A previous parking checkpoint's
					// provisional verdict is not a new execution failure.
					current.Verdict = contracts.Verdict{}
				}
				current.Lifecycle = "finished"
				current.SealedAt = store.Now()
				err = o.sealReport(context.Background(), current)
			}
		}
		o.mu.Unlock()
		if err != nil {
			o.reportSealFailed(r, fmt.Errorf("seal execution report: %w", err))
		}
	}
	if r.Lifecycle != "waiting_for_devices" && !errors.Is(context.Cause(ctx), ErrStopping) {
		current, err := o.transitionRun(context.Background(), workspace, r.RunID, lifecycle.RunEvent{Kind: "start"})
		if err != nil {
			final = append(final, contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"run_start_not_durable"}, Flags: []string{}})
			finish()
			return
		}
		r = current
	}
	final, cleanupFailures = o.executeAssignments(ctx, r, def, plan)

	finish()
}
func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
func retryEligible(a contracts.Attempt) bool {
	for _, i := range a.Inputs {
		if i.Settlement != "settled_ok" && i.Settlement != "settled_error" && i.Settlement != "rejected_before_effect" && i.Settlement != "not_sent" {
			return false
		}
	}
	for _, c := range a.Cleanup {
		if c.Status != "closed" {
			return false
		}
	}
	return true
}
func obligations(t workersup.ManifestTest) ([]contracts.Obligation, error) {
	out := []contracts.Obligation{}
	for id, raw := range t.Options.Requires {
		var source string
		if json.Unmarshal(raw, &source) == nil {
			out = append(out, contracts.Obligation{ObligationID: id, Required: true, Source: source, SourceStrength: defaultStrength(source)})
			continue
		}
		var v struct {
			Source         string
			Required       *bool
			SourceStrength string
		}
		if e := json.Unmarshal(raw, &v); e != nil {
			return nil, e
		}
		required := true
		if v.Required != nil {
			required = *v.Required
		}
		out = append(out, contracts.Obligation{ObligationID: id, Required: required, Source: v.Source, SourceStrength: func() string {
			if v.SourceStrength != "" {
				return v.SourceStrength
			}
			return defaultStrength(v.Source)
		}()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ObligationID < out[j].ObligationID })
	return out, nil
}
func (o *Orchestrator) Report(ctx context.Context, workspace, runID string) (map[string]any, error) {
	var report map[string]any
	if _, err := o.Store.Get(ctx, "report", runID, &report); err != nil {
		return nil, err
	}
	if report["workspaceId"] != workspace {
		return nil, errors.New("FORBIDDEN")
	}
	_, guard, err := o.workspaceBoundary(ctx, workspace)
	if err != nil {
		return nil, err
	}
	view, err := verifiedReport(workspace, runID, report)
	if err != nil {
		return nil, err
	}
	view, err = o.withNativeReconciliation(ctx, workspace, runID, view)
	if err != nil {
		return nil, err
	}
	if err = o.checkWorkspaceRevision(ctx, guard); err != nil {
		return nil, err
	}
	return view, nil
}
func (o *Orchestrator) sealReport(ctx context.Context, r contracts.Run) error {
	if err := o.Store.DispatchError(); err != nil {
		return err
	}
	if r.SealedAt == "" || r.Lifecycle == "waiting_for_devices" {
		return errors.New("REPORT_REQUIRES_TERMINAL_RUN")
	}
	attempts := []contracts.Attempt{}
	for _, id := range r.AttemptIDs {
		var a contracts.Attempt
		if _, e := o.Store.Get(ctx, "attempt", id, &a); e != nil {
			return e
		}
		if a.SealedAt == "" || a.RunID != r.RunID || a.AttemptID != id {
			return errors.New("REPORT_REQUIRES_SEALED_ATTEMPTS")
		}
		assignment, exists := assignmentFor(r, a.CellID)
		if !exists || assignment.DeviceID != a.DeviceID || assignment.AssignmentRevision != a.AssignmentRevision || !contains(assignment.AttemptIDs, a.AttemptID) {
			return errors.New("REPORT_ATTEMPT_ASSIGNMENT_MISMATCH")
		}
		attempts = append(attempts, a)
	}
	for i := range r.Assignments {
		cell := &r.Assignments[i]
		if len(cell.AttemptIDs) > 0 {
			cell.State = "finished"
			continue
		}
		if cell.State != "pending" {
			continue
		}
		cell.State = "not_run"
		if cell.Reason != "" {
			continue
		}
		switch {
		case r.CancelRequested || contains(r.CancelledDeviceIDs, cell.DeviceID):
			cell.Reason = "cancelled_before_start"
		case r.Lifecycle == "host_interrupted":
			cell.Reason = "host_interrupted_before_start"
		default:
			cell.Reason = "run_finished_before_attempt_registration"
			for _, failure := range r.DeviceFailures {
				if failure.DeviceID == cell.DeviceID {
					cell.Reason = "device_" + failure.Stage + "_failed_before_start"
					break
				}
			}
		}
	}
	nativeScope, nativeInputs, nativeOrigins, nativeRetries, err := o.nativeReport(ctx, r, attempts)
	if err != nil {
		return err
	}
	matrix := []CaseResult{}
	var plan RunPlan
	if r.Kind != "exploration" {
		var err error
		plan, err = o.runPlan(ctx, r)
		if err != nil {
			return err
		}
		matrix = caseResults(r, plan, attempts)
		// The matrix is the only case-result reducer. Loop-level preparation and
		// cleanup failures are additional facts, never a substitute for its cells.
		values := []contracts.Verdict{matrixVerdict(matrix)}
		if r.Verdict.Headline != "" {
			values = append(values, r.Verdict)
		}
		r.Verdict = Aggregate(values)
	}
	devices, deviceSnapshots, err := o.reportDeviceSnapshots(ctx, r, attempts)
	if err != nil {
		return err
	}
	appReceipts, err := o.reportAppReceipts(ctx, r, attempts)
	if err != nil {
		return err
	}
	manifest := []contracts.EvidenceItem{}
	issues := []map[string]any{}
	requiredRefs := map[string]bool{}
	for _, attempt := range attempts {
		for _, check := range attempt.Checks {
			if check.Required {
				for _, id := range check.EvidenceRefs {
					requiredRefs[id] = true
				}
			}
		}
		if r.Kind == "exploration" {
			for _, id := range attempt.EvidenceRefs {
				requiredRefs[id] = true
			}
		}
	}
	missingRequired := false
	seen := map[string]bool{}
	for _, attempt := range attempts {
		refs := append([]string{}, attempt.EvidenceRefs...)
		for _, check := range attempt.Checks {
			refs = append(refs, check.EvidenceRefs...)
		}
		for _, id := range refs {
			if seen[id] {
				continue
			}
			seen[id] = true
			item, verifyErr := o.Evidence.Verify(ctx, id, r.WorkspaceID)
			if verifyErr != nil {
				issues = append(issues, map[string]any{"attemptId": attempt.AttemptID, "evidenceId": id, "required": requiredRefs[id], "reason": "referenced evidence is unavailable or failed integrity verification"})
				missingRequired = missingRequired || requiredRefs[id]
			}
			if item.EvidenceID != "" && item.WorkspaceID == r.WorkspaceID {
				manifest = append(manifest, item)
			}
		}
	}
	if missingRequired {
		r.Verdict = Aggregate([]contracts.Verdict{r.Verdict, {Headline: "undetermined", ExitCode: 2, Reasons: []string{"required_evidence_unavailable_at_seal"}, Flags: []string{"evidence_incomplete"}}})
		if !contains(r.Verdict.Flags, "evidence_incomplete") {
			r.Verdict.Flags = append(r.Verdict.Flags, "evidence_incomplete")
		}
	}
	var definition workersup.Definition
	definitionAvailable := false
	if _, err := o.Store.Get(ctx, "definition", r.DefinitionHash, &definition); err == nil {
		definitionAvailable = true
	}
	report := map[string]any{"version": "1.0.0", "workspaceId": r.WorkspaceID, "run": r, "attempts": attempts, "sealedAt": r.SealedAt}
	goals, err := o.runGoals(ctx, r.WorkspaceID, r, attempts)
	if err != nil {
		return err
	}
	if len(goals) > 0 {
		report["goals"] = goals
	}
	ruleRevisions, mockStates, err := o.reportMockStates(ctx, r, attempts)
	if err != nil {
		return err
	}
	report["networkRuleRevisions"], report["mockStateSnapshots"] = ruleRevisions, mockStates
	ruleSnapshots, err := o.reportRuleSnapshots(ctx, r, attempts)
	if err != nil {
		return err
	}
	report["networkRuleSnapshots"] = ruleSnapshots
	bindingSnapshots, err := o.reportBindingSnapshots(ctx, r, attempts)
	if err != nil {
		return err
	}
	report["networkBindingSnapshots"] = bindingSnapshots
	if r.Kind == "exploration" {
		var exploration ExplorationDefinition
		if _, err := o.Store.Get(ctx, "exploration_definition", r.DefinitionHash, &exploration); err == nil {
			report["explorationDefinition"] = exploration
		}
	}
	if r.Kind == "qualification" {
		proof, err := qualificationProof(r, definition, attempts, matrix)
		if err != nil {
			return err
		}
		report["qualification"] = proof
	}
	report["matrix"] = matrix
	if r.Kind != "exploration" {
		report["executionPlan"] = plan
	}
	report["devices"] = devices
	report["deviceSnapshots"] = deviceSnapshots
	report["appReceipts"] = appReceipts
	report["nativeScope"] = nativeScope
	report["nativeInputs"] = nativeInputs
	report["nativeInputOrigins"] = nativeOrigins
	report["retryLinks"] = nativeRetries
	report["evidenceManifest"] = manifest
	report["evidenceIssues"] = issues
	if definitionAvailable {
		frozen := map[string]any{"definitionHash": definition.DefinitionHash, "manifest": definition.Manifest, "workspaceSnapshot": definition.Config["workspaceSnapshot"]}
		if project, exists := definition.Config["selectedProject"]; exists {
			frozen["selectedProject"] = project
		}
		if planningContext, exists := definition.Config["planningContext"]; exists {
			frozen["planningContext"] = planningContext
		}
		report["definition"] = frozen
	}
	_, guard, e := o.workspaceBoundary(ctx, r.WorkspaceID)
	if e != nil {
		return e
	}
	b, e := json.Marshal(report)
	if e != nil {
		return e
	}
	report["manifestHash"] = digest.Hash(b)
	report["sealedPayloadBase64"] = base64.StdEncoding.EncodeToString(b)
	var existing map[string]any
	if _, e = o.Store.Get(ctx, "report", r.RunID, &existing); e == nil {
		return errors.New("REPORT_ALREADY_SEALED")
	} else if !errors.Is(e, store.ErrNotFound) {
		return e
	}
	return o.Store.Batch(ctx, []store.Doc{guard, {Kind: "run", ID: r.RunID, Workspace: r.WorkspaceID, Value: r}, {Kind: "report", ID: r.RunID, Workspace: r.WorkspaceID, Value: report}}, "run.sealed", r.RunID, nil)
}

func (o *Orchestrator) reportSealFailed(r contracts.Run, cause error) {
	slog.Error("run finalization failed", "runId", r.RunID, "workspaceId", r.WorkspaceID, "error", cause)
	o.mu.Lock()
	defer o.mu.Unlock()
	latest, err := o.Status(context.Background(), r.WorkspaceID, r.RunID)
	if err != nil {
		o.Store.QuarantineWrites(err)
		return
	}
	if latest.SealedAt != "" {
		return
	}
	latest.Lifecycle = "host_interrupted"
	latest.Verdict = contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"report_seal_failed"}, Flags: []string{}}
	if err = o.Store.Put(context.Background(), "run", latest.RunID, latest.WorkspaceID, latest); err != nil {
		o.Store.QuarantineWrites(err)
	}
}
func (o *Orchestrator) Brief(ctx context.Context, workspace, runID, attemptID string) (string, error) {
	return o.writeBrief(ctx, workspace, runID, attemptID)
}

func (o *Orchestrator) Recover(ctx context.Context) error {
	rows, e := o.Store.RunsForRecovery(ctx)
	if e != nil {
		return e
	}
	for _, source := range rows {
		var r contracts.Run
		decodeErr := json.Unmarshal(source.Body, &r)
		documentID, code := "", ""
		if decodeErr != nil || r.RunID != source.ID || r.WorkspaceID != source.Workspace {
			documentID, code = source.ID, "STORED_RUN_INVALID"
		} else {
			var validationErr error
			documentID, code, validationErr = o.validateRecoveryRun(ctx, source.Body, r)
			if validationErr != nil {
				return validationErr
			}
		}
		if code != "" {
			if err := o.rejectRecoveryRun(ctx, source, documentID, code); err != nil {
				return err
			}
			continue
		}
		if err := o.recoverExecutionResources(ctx, r); err != nil {
			return err
		}
		if r.SealedAt != "" {
			var existing map[string]any
			if _, err := o.Store.Get(ctx, "report", r.RunID, &existing); errors.Is(err, store.ErrNotFound) {
				if err = o.sealReport(ctx, r); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			continue
		}
		if contracts.RunParkedForEngineStop(r) {
			if err := o.resumeRunQueue(ctx, r); err != nil {
				return err
			}
			continue
		}
		r.Lifecycle = "host_interrupted"
		r.SealedAt = store.Now()
		verdicts := []contracts.Verdict{{Headline: "incomplete", ExitCode: 3, Reasons: []string{"host_interrupted"}, Flags: []string{}}}
		chains := map[string][]contracts.Attempt{}
		inputs, err := o.Authority.Inputs(ctx, r.RunID)
		if err != nil {
			return err
		}
		for _, input := range inputs {
			if input.Settlement == "interrupted" || input.Settlement == "running" {
				verdicts = append(verdicts, contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"host_interrupted_with_unsettled_input"}, Flags: []string{}})
				break
			}
		}
		owners := append([]string{r.RunID}, r.AttemptIDs...)
		closures, err := o.Store.ListOwned(ctx, "closure", r.WorkspaceID, owners...)
		if err != nil {
			return err
		}
		for _, id := range r.AttemptIDs {
			var attempt contracts.Attempt
			if _, err = o.Store.Get(ctx, "attempt", id, &attempt); err != nil {
				return err
			}
			if attempt.SealedAt == "" {
				attempt.Lifecycle = "host_interrupted"
				attempt.FinishedAt = r.SealedAt
				attempt.SealedAt = r.SealedAt
				attempt.Inputs = []contracts.NativeInput{}
				for _, input := range inputs {
					if input.AttemptID == id {
						attempt.Inputs = append(attempt.Inputs, input)
					}
				}
				for _, raw := range closures {
					var closure contracts.ResourceClosure
					if err = json.Unmarshal(raw, &closure); err != nil {
						return err
					}
					if closure.OwnerID == id {
						attempt.Cleanup = append(attempt.Cleanup, closure)
					}
				}
				// The previous process may have accepted terminal metadata that
				// never reached its FULL commit. Recovery cannot reconstruct a
				// complete authored trace from the surviving events alone.
				attempt.EvidenceComplete = false
				attempt.Verdict = Verdict(attempt)
				if !contains(attempt.Verdict.Flags, "trace_incomplete") {
					attempt.Verdict.Flags = append(attempt.Verdict.Flags, "trace_incomplete")
				}
				if err = o.Store.Put(ctx, "attempt", id, r.WorkspaceID, attempt); err != nil {
					return err
				}
			}
			key := attempt.CellID
			chains[key] = append(chains[key], attempt)
		}
		for _, chain := range chains {
			sort.Slice(chain, func(i, j int) bool { return chain[i].Index < chain[j].Index })
			verdicts = append(verdicts, FoldRetry(chain, r.AllowFlaky))
		}
		for _, d := range r.DeviceIDs {
			dev, err := o.Authority.Device(ctx, d)
			if err != nil {
				return err
			}
			if dev.HoldID == "" {
				continue
			}
			var hold contracts.Hold
			_, err = o.Store.Get(ctx, "hold", dev.HoldID, &hold)
			if err != nil {
				return err
			}
			if hold.OwnerID != r.RunID || hold.WorkspaceID != r.WorkspaceID {
				continue
			}
			// Recovery must use the same ordered device finalization as a normal or
			// cancelled run: network session, executor source, preparation resources,
			// and only then the owner release. Calling the low-level release here would
			// either skip those producers or leave the fenced lane permanently busy.
			failure := o.closeRunDevice(ctx, r, d, hold)
			if failure == nil {
				var released contracts.Hold
				_, releaseErr := o.Store.Get(ctx, "hold", hold.HoldID, &released)
				if releaseErr != nil || released.State != "released" {
					failure = &contracts.ResourceClosure{ResourceID: hold.HoldID, Kind: "device_hold", OwnerID: r.RunID, OwnerScope: "run", DeviceID: d, Critical: true, RequiredForVerdict: true, Status: "unresolved", Reason: "host interrupted before proven resource release"}
					if releaseErr != nil {
						failure.Reason = releaseErr.Error()
					}
				}
			}
			if failure != nil {
				r.Cleanup = append(r.Cleanup, *failure)
				if err = o.Store.Put(ctx, "closure", failure.ResourceID, r.WorkspaceID, *failure); err != nil {
					return err
				}
				verdicts = append(verdicts, contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"host_interrupted_with_critical_resource"}, Flags: []string{}})
			}
		}
		r.Verdict = Aggregate(verdicts)
		pending := false
		for i := range r.Assignments {
			assignment := &r.Assignments[i]
			if len(assignment.AttemptIDs) > 0 {
				assignment.State = "finished"
			} else if assignment.State == "pending" && !r.CancelRequested {
				pending = true
			}
		}
		if pending && r.Kind != "exploration" {
			// A process exit cannot authorize new device work. Retain every original
			// attempt, and await an explicit assignment for the never-started cells.
			r.AssignmentRevision++
			for i := range r.Assignments {
				if r.Assignments[i].State == "pending" {
					r.Assignments[i].DeviceID = ""
					r.Assignments[i].AssignmentRevision = r.AssignmentRevision
					r.Assignments[i].Reason = "host_interrupted_before_start"
				}
			}
			r.SealedAt = ""
			r.Lifecycle = "waiting_for_devices"
			if e = o.Store.Put(ctx, "run", r.RunID, r.WorkspaceID, r); e != nil {
				return e
			}
			if err := o.resumeRunQueue(ctx, r); err != nil {
				return err
			}
			continue
		}
		if e = o.sealReport(ctx, r); e != nil {
			return e
		}
	}
	return nil
}

func (o *Orchestrator) resumeRunQueue(ctx context.Context, run contracts.Run) error {
	var definition workersup.Definition
	if _, err := o.Store.GetInWorkspace(ctx, "definition", run.DefinitionHash, run.WorkspaceID, &definition); err != nil {
		return err
	}
	_, runCtx, finish, err := o.admitRun(ctx, run.WorkspaceID, run.RunID)
	if err != nil {
		return err
	}
	go func() {
		defer finish()
		o.execute(runCtx, run, definition)
	}()
	return nil
}

func defaultStrength(source string) string {
	switch source {
	case "ui":
		return "platform-tree"
	case "network":
		return "route-only"
	case "visual":
		return "odiff"
	case "backend":
		return "http-response"
	default:
		return "author-value"
	}
}

func (o *Orchestrator) stopOwnedDevice(ctx context.Context, r contracts.Run, device string) {
	d, e := o.Authority.Device(ctx, device)
	if e != nil || d.HoldID == "" {
		return
	}
	h, e := o.Authority.Hold(ctx, d.HoldID, r.WorkspaceID)
	if e != nil || h.OwnerID != r.RunID || h.OwnerKind != "run" || h.DeviceID != device {
		return
	}
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = o.stopOwnedRunHold(stop, r.WorkspaceID, h)
}
func (o *Orchestrator) CancelDevice(ctx context.Context, workspace, id, device string) (contracts.Run, error) {
	r, err := o.stopDeviceExecution(ctx, workspace, id, device, "cancel_device")
	if err == nil && r.SealedAt == "" {
		o.stopOwnedDevice(ctx, r, device)
	}
	return r, err
}

// Stop admission before notifying the current execution context. Recovery uses
// the same stop boundary, but retains the untouched cells on the original device.
func (o *Orchestrator) stopDeviceExecution(ctx context.Context, workspace, id, device, kind string) (contracts.Run, error) {
	r, err := o.transitionRun(ctx, workspace, id, lifecycle.RunEvent{Kind: kind, DeviceID: device})
	if err != nil || r.SealedAt != "" {
		return r, err
	}
	o.StopDebugDevice(id, device)
	o.notifyAssignments(id)
	o.mu.Lock()
	execution := o.deviceExecutions[id+"/"+device]
	o.mu.Unlock()
	if execution != nil {
		execution.cancel()
	}
	return r, nil
}

func runCleanupUnresolved(resources []contracts.ResourceClosure) bool {
	return runCleanupUnresolvedForDevice(resources, "")
}

func runCleanupUnresolvedForDevice(resources []contracts.ResourceClosure, device string) bool {
	for _, resource := range resources {
		// A shared or unscoped receipt still applies to every device. Only a
		// receipt explicitly attributed to another device can be excluded.
		if device != "" && resource.DeviceID != "" && resource.DeviceID != device {
			continue
		}
		if (resource.Critical || resource.RequiredForVerdict) && resource.Status != "closed" && (resource.Status != "superseded" || resource.ProofRef == "") {
			return true
		}
	}
	return false
}
