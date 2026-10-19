package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type Orchestrator struct {
	Store         *store.Store
	Authority     *authority.Authority
	Auth          *authz.Auth
	Evidence      *evidence.Store
	Net           *netplane.Netplane
	Workers       *workersup.Supervisor
	Privacy       *privacy.Privacy
	mu            sync.Mutex
	active        map[string]context.CancelFunc
	deviceCancels map[string]context.CancelFunc
	attemptLocks  sync.Map
	attemptOps    sync.Map
}

func New(s *store.Store, a *authority.Authority, auth *authz.Auth, e *evidence.Store, n *netplane.Netplane, w *workersup.Supervisor, p *privacy.Privacy) *Orchestrator {
	return &Orchestrator{Store: s, Authority: a, Auth: auth, Evidence: e, Net: n, Workers: w, Privacy: p, active: map[string]context.CancelFunc{}, deviceCancels: map[string]context.CancelFunc{}}
}
func (o *Orchestrator) Workspace(ctx context.Context, id string) (contracts.Workspace, error) {
	var w contracts.Workspace
	_, e := o.Store.Get(ctx, "workspace", id, &w)
	return w, e
}
func (o *Orchestrator) SaveDraft(ctx context.Context, workspace, id, title, source, kind string, inputs map[string]string) (map[string]any, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if id == "" {
		id = store.ID("case")
	}
	if err := o.caseWorkspace(ctx, workspace, id); err != nil {
		return nil, err
	}
	d := map[string]any{"caseId": id, "workspaceId": workspace, "title": title, "source": source, "sourceKind": kind, "inputs": inputs, "draft": true, "updatedAt": store.Now()}
	var existing map[string]any
	if revision, err := o.Store.Get(ctx, "case_draft", id, &existing); err == nil {
		oldSource, _ := existing["source"].(string)
		if oldSource == source {
			for _, key := range []string{"mockScopes", "expected", "userPath", "contextDigest", "contextRefs"} {
				if value, ok := existing[key]; ok {
					d[key] = value
				}
			}
		}
		return d, o.Store.Batch(ctx, []store.Doc{{Kind: "case_draft", ID: id, Workspace: workspace, Value: d, Expected: &revision}}, "case.draft_saved", id, nil)
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return d, o.Store.Put(ctx, "case_draft", id, workspace, d)
}
func (o *Orchestrator) Freeze(ctx context.Context, workspace, caseID, collectionID string) (contracts.CaseVersion, error) {
	if caseID != "" {
		if err := o.caseWorkspace(ctx, workspace, caseID); err != nil {
			return contracts.CaseVersion{}, err
		}
	}
	var def workersup.Definition
	var e error
	kind, title := "typescript", caseID
	if collectionID != "" {
		_, e = o.Store.Get(ctx, "definition", collectionID, &def)
		if e == nil && def.WorkspaceID != workspace {
			e = errors.New("FORBIDDEN")
		}
		if caseID != "" && e == nil {
			var draft struct{ WorkspaceID, Title, SourceKind string }
			if _, err := o.Store.Get(ctx, "case_draft", caseID, &draft); err == nil {
				if draft.WorkspaceID != workspace {
					return contracts.CaseVersion{}, errors.New("FORBIDDEN")
				}
				title = draft.Title
				kind = draft.SourceKind
			} else if !errors.Is(err, store.ErrNotFound) {
				return contracts.CaseVersion{}, err
			}
		}
	} else {
		var draft struct {
			WorkspaceID, Title, Source, SourceKind string
			Inputs                                 map[string]string
			MockScopes                             map[string]any
		}
		_, e = o.Store.Get(ctx, "case_draft", caseID, &draft)
		if e != nil {
			return contracts.CaseVersion{}, e
		}
		if draft.WorkspaceID != workspace {
			return contracts.CaseVersion{}, errors.New("FORBIDDEN")
		}
		if _, err := o.Workspace(ctx, workspace); err != nil {
			return contracts.CaseVersion{}, err
		}
		if draft.SourceKind != "flow" {
			return contracts.CaseVersion{}, errors.New("Use collect for author TypeScript entry modules")
		}
		config := map[string]any{}
		if draft.MockScopes != nil {
			config["mockScopes"] = draft.MockScopes
		}
		def, e = o.Collect(ctx, workspace, []string{}, config, draft.Source, draft.Inputs)
		kind = draft.SourceKind
		title = draft.Title
	}
	if e != nil {
		return contracts.CaseVersion{}, e
	}
	if caseID == "" {
		caseID = store.ID("case")
	}
	if title == "" && len(def.Manifest) > 0 {
		title = def.Manifest[0].Title
	}
	if e := o.validateDefinition(ctx, def, "draft"); e != nil {
		return contracts.CaseVersion{}, e
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.caseWorkspace(ctx, workspace, caseID); err != nil {
		return contracts.CaseVersion{}, err
	}
	versions, e := o.Store.List(ctx, "case_version", workspace)
	if e != nil {
		return contracts.CaseVersion{}, e
	}
	version := int64(1)
	for _, b := range versions {
		var c contracts.CaseVersion
		if json.Unmarshal(b, &c) == nil && c.CaseID == caseID && c.Version >= version {
			version = c.Version + 1
		}
	}
	for _, t := range def.Manifest {
		if t.Options.Reset["ios"] == "app-data" {
			return contracts.CaseVersion{}, errors.New("iOS does not support reset.app-data; declare reinstall")
		}
	}
	c := contracts.CaseVersion{CaseID: caseID, Version: version, WorkspaceID: workspace, Title: title, DefinitionHash: def.DefinitionHash, FrozenAt: store.Now(), SourceKind: kind, Draft: false}
	return c, o.Store.Put(ctx, "case_version", fmt.Sprintf("%s:%d", caseID, version), workspace, c)
}
func (o *Orchestrator) Start(ctx context.Context, workspace, definition string, devices []string, kind string, allowFlaky, borrow bool) (contracts.Run, error) {
	if err := o.Store.DispatchError(); err != nil {
		return contracts.Run{}, err
	}
	if len(devices) == 0 {
		return contracts.Run{}, errors.New("select explicit devices")
	}
	seen := map[string]bool{}
	for _, d := range devices {
		if seen[d] {
			return contracts.Run{}, errors.New("duplicate device selection")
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
	identity, e := o.Workers.Identity(ctx)
	if e != nil {
		return contracts.Run{}, e
	}
	if def.Runtime != identity {
		return contracts.Run{}, errors.New("DEFINITION_RUNTIME_MISMATCH")
	}
	if e := o.validateDeviceAdmission(ctx, def, devices); e != nil {
		return contracts.Run{}, e
	}
	r := contracts.Run{RunID: store.ID("run"), WorkspaceID: workspace, DefinitionHash: definition, DeviceIDs: devices, Kind: kind, Lifecycle: "queued", AttemptIDs: []string{}, CreatedAt: store.Now(), AllowFlaky: allowFlaky, Cleanup: []contracts.ResourceClosure{}}
	plan, e := o.planRun(ctx, r, def)
	if e != nil {
		return contracts.Run{}, e
	}
	if e = o.Store.Batch(ctx, []store.Doc{{Kind: "run", ID: r.RunID, Workspace: workspace, Value: r, CreateOnly: true}, {Kind: "run_plan", ID: r.RunID, Workspace: workspace, Value: plan, CreateOnly: true}, {Kind: "run_native_scope", ID: r.RunID, Workspace: workspace, Value: emptyNativeScope(r), CreateOnly: true}}, "run.queued", r.RunID, nil); e != nil {
		return r, e
	}
	runCtx, cancel := context.WithCancel(context.Background())
	o.mu.Lock()
	o.active[r.RunID] = cancel
	o.mu.Unlock()
	go func() {
		defer cancel()
		defer func() { o.mu.Lock(); delete(o.active, r.RunID); o.mu.Unlock() }()
		o.execute(runCtx, r, def, borrow)
	}()
	return r, nil
}
func (o *Orchestrator) Status(ctx context.Context, workspace, id string) (contracts.Run, error) {
	var r contracts.Run
	_, e := o.Store.Get(ctx, "run", id, &r)
	if e == nil && r.WorkspaceID != workspace {
		e = errors.New("FORBIDDEN")
	}
	return r, e
}
func (o *Orchestrator) Cancel(ctx context.Context, workspace, id string) (contracts.Run, error) {
	r, err := o.transitionRun(ctx, workspace, id, lifecycle.RunEvent{Kind: "cancel"})
	if err != nil || r.SealedAt != "" {
		return r, err
	}
	o.mu.Lock()
	cancel := o.active[id]
	o.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, device := range r.DeviceIDs {
		o.stopOwnedDevice(ctx, r, device)
	}
	return r, nil
}
func (o *Orchestrator) execute(ctx context.Context, r contracts.Run, def workersup.Definition, borrow bool) {
	workspace := r.WorkspaceID
	plan, err := o.runPlan(ctx, r)
	if err != nil {
		o.reportSealFailed(r)
		return
	}
	holds := map[string]contracts.Hold{}
	devices := []string{}
	applicable := map[string]map[string]bool{}
	for _, cell := range plan.Cells {
		if !cell.Applicable {
			continue
		}
		if applicable[cell.DeviceID] == nil {
			applicable[cell.DeviceID] = map[string]bool{}
			devices = append(devices, cell.DeviceID)
		}
		applicable[cell.DeviceID][cell.TestID] = true
	}
	sort.Strings(devices)
	final := []contracts.Verdict{}
	var resultMu sync.Mutex
	started := map[string]bool{}
	finish := func() {
		for device, hold := range holds {
			if !started[device] {
				// Admission failed before any device execution goroutine existed.
				_ = o.retireDeviceExecution(context.Background(), workspace, hold)
			}
		}
		r.Cleanup = append(r.Cleanup, o.closeRunDevices(context.Background(), r, holds)...)
		if runCleanupUnresolved(r.Cleanup) {
			final = append(final, contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"run_critical_cleanup_unresolved"}, Flags: []string{}})
		}
		if len(final) > 0 {
			r.Verdict = Aggregate(final)
		}
		r.Lifecycle = "finished"
		r.SealedAt = store.Now()
		o.mu.Lock()
		latest, err := o.Status(context.Background(), workspace, r.RunID)
		if err == nil {
			r.CancelRequested = latest.CancelRequested
			r.CancelledDeviceIDs = latest.CancelledDeviceIDs
		}
		err = o.sealReport(context.Background(), r)
		o.mu.Unlock()
		if err != nil {
			o.reportSealFailed(r)
		}
	}
	// Stable ordered multi-resource admission; roll back only proven-releasable reservations.
	for _, device := range devices {
		if ctx.Err() != nil {
			final = append(final, contracts.Verdict{Headline: "incomplete", ExitCode: 3, Reasons: []string{"cancelled_before_admission"}, Flags: []string{}})
			finish()
			return
		}
		h, err := o.Authority.Acquire(ctx, workspace, device, r.RunID, "run")
		if err != nil {
			final = append(final, contracts.Verdict{Headline: "incomplete", ExitCode: 3, Reasons: []string{"device_admission_failed"}, Flags: []string{}})
			finish()
			return
		}
		holds[device] = h
		if err = o.recordRunHold(context.Background(), r, h); err != nil {
			final = append(final, contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"run_native_holder_not_durable"}, Flags: []string{}})
			finish()
			return
		}
		_, err = o.Net.Borrow(ctx, workspace, device, r.RunID, borrow)
		if err != nil {
			final = append(final, contracts.Verdict{Headline: "incomplete", ExitCode: 3, Reasons: []string{"manual_network_busy"}, Flags: []string{}})
			finish()
			return
		}
	}
	current, err := o.transitionRun(context.Background(), workspace, r.RunID, lifecycle.RunEvent{Kind: "start"})
	if err != nil {
		final = append(final, contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"run_start_not_durable"}, Flags: []string{}})
		finish()
		return
	}
	r = current
	var group sync.WaitGroup
	for _, device := range devices {
		device := device
		started[device] = true
		group.Add(1)
		go func() {
			defer group.Done()
			defer o.retireDeviceExecution(context.Background(), workspace, holds[device])
			deviceCtx, releaseContext, contextErr := o.deviceExecutionContext(ctx, r, device)
			defer releaseContext()
			if contextErr != nil {
				resultMu.Lock()
				final = append(final, contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"run_device_state_unavailable"}, Flags: []string{}})
				resultMu.Unlock()
				return
			}
			d, err := o.Authority.Device(deviceCtx, device)
			if err != nil {
				resultMu.Lock()
				final = append(final, contracts.Verdict{Headline: "incomplete", ExitCode: 3, Reasons: []string{"device_unavailable"}, Flags: []string{}})
				resultMu.Unlock()
				return
			}
			if err := o.installOnce(deviceCtx, r, d, holds[device], def); err != nil {
				resultMu.Lock()
				final = append(final, contracts.Verdict{Headline: "incomplete", ExitCode: 3, Reasons: []string{"run_install_not_completed"}, Flags: []string{}})
				resultMu.Unlock()
				return
			}
			for _, test := range def.Manifest {
				if !applicable[device][test.TestID] {
					continue
				}
				for index := 0; index <= test.Options.Retry; index++ {
					a := o.runAttempt(deviceCtx, r, def, test, d, holds[device], index)
					if a.Verdict.Headline != "fail" || a.ResetReceipt == "" || !retryEligible(a) || deviceCtx.Err() != nil {
						break
					}
				}
				if deviceCtx.Err() != nil {
					break
				}
				currentDevice, err := o.Authority.Device(deviceCtx, device)
				if err != nil || currentDevice.Fenced {
					break
				}
			}
		}()
	}
	group.Wait()
	current, err = o.Status(context.Background(), workspace, r.RunID)
	if err == nil {
		r.AttemptIDs = current.AttemptIDs
		r.CancelledDeviceIDs = current.CancelledDeviceIDs
		r.CancelRequested = current.CancelRequested
	}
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
	pc, guard, err := o.privacyBoundary(ctx, workspace)
	if err != nil {
		return nil, err
	}
	view, err := protectedReport(pc, workspace, runID, report)
	if err != nil {
		return nil, err
	}
	if err = o.checkPrivacyRevision(ctx, guard); err != nil {
		return nil, err
	}
	return view, nil
}
func (o *Orchestrator) sealReport(ctx context.Context, r contracts.Run) error {
	if err := o.Store.DispatchError(); err != nil {
		return err
	}
	attempts := []contracts.Attempt{}
	for _, id := range r.AttemptIDs {
		var a contracts.Attempt
		if _, e := o.Store.Get(ctx, "attempt", id, &a); e != nil {
			return e
		}
		if a.SealedAt == "" || a.RunID != r.RunID {
			return errors.New("REPORT_REQUIRES_SEALED_ATTEMPTS")
		}
		attempts = append(attempts, a)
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
	devices := []contracts.Device{}
	for _, id := range r.DeviceIDs {
		device, e := o.Authority.Device(ctx, id)
		if e != nil {
			return e
		}
		devices = append(devices, device)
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
	report := map[string]any{"version": "1.0.0", "workspaceId": r.WorkspaceID, "run": r, "attempts": attempts, "sealedAt": r.SealedAt, "notice": "已处理已知政策对象，不保证清除未知个人信息。"}
	if r.Kind == "exploration" {
		var exploration ExplorationDefinition
		if _, err := o.Store.Get(ctx, "exploration_definition", r.DefinitionHash, &exploration); err == nil {
			report["explorationDefinition"] = exploration
		}
	}
	report["matrix"] = matrix
	if r.Kind != "exploration" {
		report["executionPlan"] = plan
	}
	report["devices"] = devices
	report["nativeScope"] = nativeScope
	report["nativeInputs"] = nativeInputs
	report["nativeInputOrigins"] = nativeOrigins
	report["retryLinks"] = nativeRetries
	report["evidenceManifest"] = manifest
	report["evidenceIssues"] = issues
	if definitionAvailable {
		report["definition"] = map[string]any{"definitionHash": definition.DefinitionHash, "runtime": definition.Runtime, "manifest": definition.Manifest, "workspaceSnapshot": definition.Config["workspaceSnapshot"]}
	}
	pc, guard, e := o.privacyBoundary(ctx, r.WorkspaceID)
	if e != nil {
		return e
	}
	report = pc.RedactValue(report).(map[string]any)
	b, e := json.Marshal(report)
	if e != nil {
		return e
	}
	report["manifestHash"] = privacy.Hash(b)
	report["sealedPayloadBase64"] = base64.StdEncoding.EncodeToString(b)
	var existing map[string]any
	if _, e = o.Store.Get(ctx, "report", r.RunID, &existing); e == nil {
		return errors.New("REPORT_ALREADY_SEALED")
	} else if !errors.Is(e, store.ErrNotFound) {
		return e
	}
	return o.Store.Batch(ctx, []store.Doc{guard, {Kind: "run", ID: r.RunID, Workspace: r.WorkspaceID, Value: r}, {Kind: "report", ID: r.RunID, Workspace: r.WorkspaceID, Value: report}}, "run.sealed", r.RunID, nil)
}

func (o *Orchestrator) reportSealFailed(r contracts.Run) {
	o.mu.Lock()
	defer o.mu.Unlock()
	latest, err := o.Status(context.Background(), r.WorkspaceID, r.RunID)
	if err != nil {
		o.Store.QuarantineWrites()
		return
	}
	if latest.SealedAt != "" {
		return
	}
	latest.Lifecycle = "host_interrupted"
	latest.Verdict = contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"report_seal_failed"}, Flags: []string{}}
	if err = o.Store.Put(context.Background(), "run", latest.RunID, latest.WorkspaceID, latest); err != nil {
		o.Store.QuarantineWrites()
	}
}
func (o *Orchestrator) Brief(ctx context.Context, workspace, runID, attemptID string) (string, error) {
	report, e := o.Report(ctx, workspace, runID)
	if e != nil {
		return "", e
	}
	w, e := o.Workspace(ctx, workspace)
	if e != nil {
		return "", e
	}
	dir := filepath.Join(w.Root, ".vilox", "briefs")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", e
	}
	resolved, e := filepath.EvalSymlinks(dir)
	if e != nil {
		return "", e
	}
	root, e := filepath.EvalSymlinks(w.Root)
	if e != nil {
		return "", e
	}
	rel, e := filepath.Rel(root, resolved)
	if e != nil || rel != ".vilox/briefs" {
		return "", errors.New("BRIEF_PATH_ESCAPES_WORKSPACE")
	}
	pc, guard, e := o.privacyBoundary(ctx, workspace)
	if e != nil {
		return "", e
	}
	report, e = protectedReport(pc, workspace, runID, report)
	if e != nil {
		return "", e
	}
	b, e := json.MarshalIndent(report, "", "  ")
	if e != nil {
		return "", e
	}
	text := "# Vilox 修复提案\n\n此文件只描述问题，不修改源码或历史结论。\n\n运行：" + runID + "\n尝试：" + pc.RedactValue(attemptID).(string) + "\n\n```json\n" + string(b) + "\n```\n"
	path := filepath.Join(dir, store.ID("brief")+".md")
	if e = o.checkPrivacyRevision(ctx, guard); e != nil {
		return "", e
	}
	return path, os.WriteFile(path, []byte(text), 0600)
}
func (o *Orchestrator) Recover(ctx context.Context) error {
	rows, e := o.Store.List(ctx, "run", "")
	if e != nil {
		return e
	}
	for _, raw := range rows {
		var r contracts.Run
		if e = json.Unmarshal(raw, &r); e != nil {
			return e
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
		r.Lifecycle = "host_interrupted"
		r.SealedAt = store.Now()
		verdicts := []contracts.Verdict{{Headline: "incomplete", ExitCode: 3, Reasons: []string{"host_interrupted"}, Flags: []string{}}}
		chains := map[string][]contracts.Attempt{}
		inputs, err := o.Authority.Inputs(ctx, r.RunID)
		if err != nil {
			return err
		}
		for _, input := range inputs {
			if input.Settlement == "unknown_in_flight" || input.Settlement == "unknown_maybe_dispatched" {
				verdicts = append(verdicts, contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"host_interrupted_with_unsettled_input"}, Flags: []string{}})
				break
			}
		}
		closures, err := o.Store.List(ctx, "closure", r.WorkspaceID)
		if err != nil {
			return err
		}
		for _, id := range r.AttemptIDs {
			var attempt contracts.Attempt
			if _, err = o.Store.Get(ctx, "attempt", id, &attempt); err != nil {
				return err
			}
			if attempt.SealedAt == "" {
				if err = o.Auth.RevokeAttempt(ctx, id, r.WorkspaceID); err != nil {
					return err
				}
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
				if attempt.BindingID != "" {
					attempt.EvidenceComplete = false
				}
				attempt.Verdict = Verdict(attempt)
				if err = o.Store.Put(ctx, "attempt", id, r.WorkspaceID, attempt); err != nil {
					return err
				}
			}
			key := attempt.DeviceID + "/" + attempt.TestID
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
			if dev.HoldID != "" {
				var hold contracts.Hold
				_, err := o.Store.Get(ctx, "hold", dev.HoldID, &hold)
				if err != nil {
					return err
				}
				if hold.OwnerID == r.RunID && hold.WorkspaceID == r.WorkspaceID {
					if err = o.Authority.Release(ctx, r.WorkspaceID, hold.HoldID); err != nil {
						closure := contracts.ResourceClosure{ResourceID: hold.HoldID, Kind: "device_hold", OwnerID: r.RunID, OwnerScope: "run", DeviceID: d, Critical: true, RequiredForVerdict: true, Status: "unresolved", Reason: "host interrupted before proven resource release"}
						r.Cleanup = append(r.Cleanup, closure)
						if err = o.Store.Put(ctx, "closure", hold.HoldID, r.WorkspaceID, closure); err != nil {
							return err
						}
						verdicts = append(verdicts, contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{"host_interrupted_with_critical_resource"}, Flags: []string{}})
					}
				}
			}
		}
		r.Verdict = Aggregate(verdicts)
		if e = o.sealReport(ctx, r); e != nil {
			return e
		}
	}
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
	if e != nil || h.OwnerID != r.RunID {
		return
	}
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = o.Authority.Stop(stop, r.WorkspaceID, device)
}
func (o *Orchestrator) CancelDevice(ctx context.Context, workspace, id, device string) (contracts.Run, error) {
	r, err := o.transitionRun(ctx, workspace, id, lifecycle.RunEvent{Kind: "cancel_device", DeviceID: device})
	if err != nil || r.SealedAt != "" {
		return r, err
	}
	o.mu.Lock()
	cancel := o.deviceCancels[id+"/"+device]
	o.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	o.stopOwnedDevice(ctx, r, device)
	return r, nil
}

func runCleanupUnresolved(resources []contracts.ResourceClosure) bool {
	for _, resource := range resources {
		if (resource.Critical || resource.RequiredForVerdict) && resource.Status != "closed" && (resource.Status != "superseded" || resource.ProofRef == "") {
			return true
		}
	}
	return false
}
