package authority

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type executorReplacement struct {
	Public            contracts.ExecutorReplacement      `json:"public"`
	Device            contracts.Device                   `json:"device"`
	WorkspaceRevision int64                              `json:"workspaceRevision"`
	RequestHash       string                             `json:"requestHash"`
	Artifact          string                             `json:"artifact"`
	TestArtifact      string                             `json:"testArtifact"`
	Products          []providers.ProductEntry           `json:"products"`
	Retirement        *providers.ExecutorRetirement      `json:"retirement,omitempty"`
	Scope             providers.ExecutorReplacementScope `json:"scope"`
}
type replacementOwner struct{ ReplacementID, PrincipalID, Workspace string }
type replacementKey struct{}

func replacementContext(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, replacementKey{}, id)
}
func (a *Authority) replacementGuard(ctx context.Context, device string) ([]store.Doc, error) {
	var owner replacementOwner
	revision, err := a.Store.Get(ctx, "executor_replacement_owner", device, &owner)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if id, _ := ctx.Value(replacementKey{}).(string); id == "" || id != owner.ReplacementID {
		return nil, errors.New("EXECUTOR_REPLACEMENT_IN_PROGRESS")
	}
	return []store.Doc{{Kind: "executor_replacement_owner", ID: device, Workspace: owner.Workspace, Expected: &revision, ReadOnly: true}}, nil
}
func (a *Authority) loadReplacement(ctx context.Context, workspace, principal, id string) (executorReplacement, int64, error) {
	var r executorReplacement
	rev, err := a.Store.GetInWorkspace(ctx, "executor_replacement", id, workspace, &r)
	if err == nil && r.Public.PrincipalID != principal {
		err = errors.New("EXECUTOR_REPLACEMENT_OWNER_MISMATCH")
	}
	return r, rev, err
}
func (a *Authority) PlanExecutorReplacement(ctx context.Context, workspace, principal, id, device, preparation, artifact, testArtifact string) (contracts.ExecutorReplacement, error) {
	var zero contracts.ExecutorReplacement
	if id == "" || principal == "" || workspace == "" {
		return zero, errors.New("EXECUTOR_REPLACEMENT_IDENTITY_REQUIRED")
	}
	path, err := filepath.Abs(artifact)
	if err != nil || artifact == "" {
		return zero, errors.New("EXECUTOR_REPLACEMENT_ARTIFACT_REQUIRED")
	}
	testPath := ""
	if testArtifact != "" {
		testPath, err = filepath.Abs(testArtifact)
		if err != nil {
			return zero, err
		}
	}
	identity := []string{workspace, principal, device, preparation, path}
	if testPath != "" {
		identity = append(identity, testPath)
	}
	raw, _ := json.Marshal(identity)
	hash := digest.Hash(raw)
	if old, _, e := a.loadReplacement(ctx, workspace, principal, id); e == nil {
		if old.RequestHash != hash {
			return zero, errors.New("EXECUTOR_REPLACEMENT_ID_CONFLICT")
		}
		return old.Public, nil
	} else if !errors.Is(e, store.ErrNotFound) {
		return zero, e
	}
	lock := a.lane(device)
	lock.Lock()
	var d contracts.Device
	_, e := a.Store.Get(ctx, "device", device, &d)
	if e != nil {
		lock.Unlock()
		return zero, e
	}
	var prior contracts.PreparationRecord
	pr, e := a.Store.GetInWorkspace(ctx, "preparation", preparation, workspace, &prior)
	if e == nil {
		e = replacementEligible(d, prior)
		if e == nil {
			e = a.replacementHoldReleased(ctx, d, workspace)
		}
		if e == nil && (d.Platform == "harmony" && testPath == "" || d.Platform == "android" && testPath != "") {
			e = errors.New("EXECUTOR_REPLACEMENT_TEST_ARTIFACT_SCOPE_INVALID")
		}
	}
	if e == nil {
		_, e = a.replacementGuard(ctx, device)
	}
	var ws contracts.Workspace
	wr := int64(0)
	if e == nil {
		wr, e = a.Store.Get(ctx, "workspace", workspace, &ws)
	}
	lock.Unlock()
	if e != nil {
		return zero, e
	}
	d, e = a.resolvePreparationCarrier(ctx, d, prior, nil)
	if e != nil {
		return zero, e
	}
	adapter, ok := a.providers[d.Platform].(providers.ExecutorReplacementAdapter)
	if !ok {
		return zero, errors.New("EXECUTOR_REPLACEMENT_UNSUPPORTED")
	}
	// The same preparation planner validates package/signature/platform and scope.
	// Its read-only plan does not freeze/install or dispatch any setup step.
	nextID := store.ID("prepare")
	planned := contracts.PreparationRecord{PreparationID: nextID, WorkspaceID: workspace, DeviceID: device, Kind: "native", State: "preparing", BaseDevice: d, Parameters: map[string]any{}, Resources: []contracts.ResourceClosure{}, Steps: []contracts.PreparationStep{}, Dependencies: []string{}, StudioInstance: a.studioInstance}
	planned, e = a.providers[d.Platform].PlanPreparation(ctx, planned, providers.Preparation{WorkspaceID: workspace, Artifact: path, TestArtifact: testPath})
	if e != nil {
		return zero, e
	}
	snapshot := prior
	snapshot.BaseDevice = d
	scope, e := adapter.PlanExecutorReplacement(ctx, snapshot, id)
	if e != nil {
		return zero, e
	}
	products, e := replacementProducts(planned)
	if e != nil {
		return zero, e
	}
	artifactHash := providers.Parameter(planned, "artifactHash")
	if artifactHash == "" || scope.Device.DeviceID != device || scope.PreparationID != preparation || scope.Hardware != d.PlatformIdentityRef || scope.PackageID != "dev.vilox.mobile" {
		return zero, errors.New("EXECUTOR_REPLACEMENT_SCOPE_INVALID")
	}
	now := store.Now()
	r := executorReplacement{Public: contracts.ExecutorReplacement{ReplacementID: id, WorkspaceID: workspace, DeviceID: device, PreparationID: preparation, PreparationRevision: strconv.FormatInt(pr, 10), PrincipalID: principal, PlatformIdentityRef: d.PlatformIdentityRef, UserID: scope.UserID, ArtifactHash: artifactHash, TestArtifactHash: providers.Parameter(planned, "testArtifactHash"), NewPreparationID: nextID, PackageIDs: []string{"dev.vilox.mobile"}, State: "planned", Stage: "plan", CreatedAt: now, UpdatedAt: now}, Device: d, WorkspaceRevision: wr, RequestHash: hash, Artifact: path, TestArtifact: testPath, Products: products, Scope: scope}
	lock.Lock()
	defer lock.Unlock()
	var current contracts.Device
	currentRevision, e := a.Store.Get(ctx, "device", device, &current)
	if e == nil {
		e = replacementEligible(current, prior)
	}
	if e == nil {
		e = a.replacementHoldReleased(ctx, current, workspace)
	}
	if e == nil && !sameReplacementGeneration(d, current) {
		e = errors.New("EXECUTOR_REPLACEMENT_REVISION_CHANGED")
	}
	if e == nil {
		_, e = a.replacementGuard(ctx, device)
	}
	if e != nil {
		return zero, e
	}
	e = a.Store.Batch(ctx, []store.Doc{{Kind: "executor_replacement", ID: id, Workspace: workspace, Value: r, CreateOnly: true}, {Kind: "device", ID: device, Expected: &currentRevision, ReadOnly: true}, {Kind: "preparation", ID: preparation, Workspace: workspace, Expected: &pr, ReadOnly: true}, {Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &wr, ReadOnly: true}}, "device.executor_replacement_planned", device, map[string]any{"replacementId": id})
	return r.Public, e
}

// Inventory/control observations share the device document with effect state.
// Compare the frozen executor generation, then CAS the freshly read revision
// at admission; changing display/probe facts cannot invalidate this plan.
func sameReplacementGeneration(a, b contracts.Device) bool {
	return sameControlIdentity(a, b) && a.Kind == b.Kind &&
		a.DebugTarget == b.DebugTarget && a.ConnectionGeneration == b.ConnectionGeneration &&
		a.BootIdentity == b.BootIdentity && a.NativeSequence == b.NativeSequence &&
		a.OSVersion == b.OSVersion && slices.Equal(a.Architectures, b.Architectures)
}

func replacementEligible(d contracts.Device, r contracts.PreparationRecord) error {
	if (d.Platform != "android" && d.Platform != "harmony") || d.DeviceID != r.DeviceID || d.PreparationID != r.PreparationID || d.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef || r.Kind != "native" {
		return errors.New("EXECUTOR_REPLACEMENT_SCOPE_INVALID")
	}
	if d.ActiveInputID != "" {
		return errors.New("DEVICE_BUSY")
	}
	if r.State == "preparing" || r.State == "resources_closed" || r.State == "superseded" {
		return errors.New("EXECUTOR_REPLACEMENT_PREPARATION_CHANGED")
	}
	return nil
}

// replacementHoldReleased reports whether a device hold belongs to a sealed
// run and can no longer admit inputs. Only then may an executor replacement
// proceed while the formal hold release is still finalizing.
func (a *Authority) replacementHoldReleased(ctx context.Context, d contracts.Device, workspace string) error {
	if d.HoldID == "" {
		return nil
	}
	hold, err := a.Hold(ctx, d.HoldID, workspace)
	if err != nil {
		return err
	}
	if hold.State == "active" {
		return errors.New("DEVICE_BUSY")
	}
	var run contracts.Run
	if _, err := a.Store.GetInWorkspace(ctx, "run", hold.OwnerID, workspace, &run); err != nil {
		return errors.New("DEVICE_BUSY")
	}
	if run.SealedAt == "" {
		return errors.New("DEVICE_BUSY")
	}
	return nil
}
func (a *Authority) saveReplacement(ctx context.Context, r executorReplacement, revision int64, extra []store.Doc, event string) error {
	r.Public.UpdatedAt = store.Now()
	docs := []store.Doc{{Kind: "executor_replacement", ID: r.Public.ReplacementID, Workspace: r.Public.WorkspaceID, Value: r, Expected: &revision}}
	docs = append(docs, extra...)
	return a.Store.Batch(ctx, docs, event, r.Public.DeviceID, map[string]any{"replacementId": r.Public.ReplacementID, "state": r.Public.State, "stage": r.Public.Stage})
}
func (a *Authority) replacementOwner(ctx context.Context, r executorReplacement) (contracts.Device, int64, contracts.PreparationRecord, int64, []store.Doc, error) {
	var d contracts.Device
	dr, err := a.Store.Get(ctx, "device", r.Public.DeviceID, &d)
	var prior contracts.PreparationRecord
	pr := int64(0)
	if err == nil {
		pr, err = a.Store.GetInWorkspace(ctx, "preparation", r.Public.PreparationID, r.Public.WorkspaceID, &prior)
	}
	expected := r.Device
	expected.Fenced = true // The replacement admission itself installs this fence.
	if err == nil && (!sameReplacementGeneration(expected, d) || d.HoldID != "" || d.ActiveInputID != "" || !d.Fenced) {
		err = errors.New("EXECUTOR_REPLACEMENT_OWNER_CHANGED")
	}
	var guards []store.Doc
	if err == nil {
		guards, err = a.replacementGuard(replacementContext(ctx, r.Public.ReplacementID), d.DeviceID)
		if err == nil && len(guards) == 0 {
			err = errors.New("EXECUTOR_REPLACEMENT_OWNER_CHANGED")
		}
	}
	return d, dr, prior, pr, guards, err
}
func (a *Authority) replacementFailure(ctx context.Context, r executorReplacement, code string, unknown bool) (contracts.ExecutorReplacement, error) {
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	lock := a.lane(r.Public.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	latest, rev, err := a.loadReplacement(persist, r.Public.WorkspaceID, r.Public.PrincipalID, r.Public.ReplacementID)
	if err != nil {
		return r.Public, err
	}
	if latest.Public.State == "completed" {
		return latest.Public, nil
	}
	latest.Public.State = "failed"
	if unknown {
		latest.Public.State = "unknown"
	}
	latest.Public.ErrorCode = code
	var guards []store.Doc
	if latest.Public.Stage == "uninstall" {
		_, dr, prior, pr, owned, e := a.replacementOwner(persist, latest)
		if e != nil {
			return latest.Public, e
		}
		if !unknown {
			owned[0].ReadOnly, owned[0].Delete = false, true
			latest.Public.ReleasedAt = store.Now()
		}
		guards = append(owned, store.Doc{Kind: "device", ID: latest.Public.DeviceID, Expected: &dr, ReadOnly: true}, replacementAttention(prior, pr, code))
	}
	return latest.Public, a.saveReplacement(persist, latest, rev, guards, "device.executor_replacement_unconfirmed")
}

func replacementAttention(prior contracts.PreparationRecord, revision int64, code string) store.Doc {
	// The replacement writer ended. Keep its resource ledger and any unknown
	// effect intact, but stop presenting the retired preparation as in flight.
	prior.State, prior.ErrorCode, prior.UpdatedAt = "needs_attention", code, store.Now()
	return store.Doc{Kind: "preparation", ID: prior.PreparationID, Workspace: prior.WorkspaceID, Value: prior, Expected: &revision}
}

func (a *Authority) ExecuteExecutorReplacement(ctx context.Context, workspace, principal, id string) (contracts.ExecutorReplacement, error) {
	r, rev, err := a.loadReplacement(ctx, workspace, principal, id)
	if err != nil {
		return r.Public, err
	}
	fencer, canFence := a.providers[r.Device.Platform].(providers.ExecutorUninstallFencer)
	fenceUnknown := canFence && r.Public.State == "unknown" && r.Public.Stage == "uninstall" && r.Public.ReleasedAt == ""
	resumable := r.Public.ReleasedAt == "" && (r.Public.State == "closing" || r.Public.State == "preparing" || r.Public.State == "failed" && (r.Public.Stage == "host" || r.Public.Stage == "resources" || r.Public.Stage == "prepare"))
	if r.Public.State != "planned" && r.Public.State != "retired" && !resumable && !fenceUnknown {
		return a.ExecutorReplacement(ctx, workspace, principal, id)
	}
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return r.Public, errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	key := "replacement:" + id
	lock := a.lane(r.Public.DeviceID)
	lock.Lock()
	a.mu.Lock()
	active := a.preparations[key] != nil
	a.mu.Unlock()
	if active {
		lock.Unlock()
		return r.Public, errors.New("EXECUTOR_REPLACEMENT_IN_PROGRESS")
	}
	bound, cancel := context.WithCancel(ctx)
	call := &preparationCall{cancel: cancel, done: make(chan struct{})}
	a.mu.Lock()
	a.preparations[key] = call
	a.mu.Unlock()
	defer a.finishPreparation(key, call)
	if r.Public.State == "planned" {
		if artifactErr := r.checkArtifacts(); artifactErr != nil {
			lock.Unlock()
			return r.Public, errors.New("EXECUTOR_REPLACEMENT_ARTIFACT_CHANGED")
		}
		var d contracts.Device
		dr, e := a.Store.Get(bound, "device", r.Public.DeviceID, &d)
		var prior contracts.PreparationRecord
		pr := int64(0)
		if e == nil {
			pr, e = a.Store.GetInWorkspace(bound, "preparation", r.Public.PreparationID, workspace, &prior)
		}
		if e == nil {
			e = replacementEligible(d, prior)
		}
		if e == nil {
			e = a.replacementHoldReleased(bound, d, workspace)
		}
		if e == nil && (!sameReplacementGeneration(r.Device, d) || strconv.FormatInt(pr, 10) != r.Public.PreparationRevision) {
			e = errors.New("EXECUTOR_REPLACEMENT_REVISION_CHANGED")
		}
		a.mu.Lock()
		oldCall := a.preparations[r.Public.PreparationID]
		a.mu.Unlock()
		if e == nil && oldCall != nil {
			e = errors.New("PREPARATION_CLOSURE_IN_PROGRESS")
		}
		if e != nil {
			lock.Unlock()
			return r.Public, e
		}
		d.Fenced = true
		d.Control = contracts.DeviceControl{Status: "needs_attention", Basis: "explicit executor replacement owns this connection", CheckedAt: store.Now()}
		r.Public.State, r.Public.Stage = "closing", "host"
		e = a.saveReplacement(bound, r, rev, []store.Doc{{Kind: "device", ID: d.DeviceID, Value: d, Expected: &dr}, {Kind: "preparation", ID: prior.PreparationID, Workspace: workspace, ReadOnly: true, Expected: &pr}, {Kind: "workspace", ID: workspace, Workspace: workspace, ReadOnly: true, Expected: &r.WorkspaceRevision}, {Kind: "executor_replacement_owner", ID: d.DeviceID, Workspace: workspace, Value: replacementOwner{id, principal, workspace}, CreateOnly: true}}, "device.executor_replacement_admitted")
		if e != nil {
			lock.Unlock()
			return r.Public, e
		}
	}
	lock.Unlock()
	release, err := a.nativeTurn(bound, r.Public.DeviceID)
	if err != nil {
		if fenceUnknown {
			return r.Public, err
		}
		return a.replacementFailure(ctx, r, "EXECUTOR_REPLACEMENT_LANE_UNCONFIRMED", false)
	}
	defer release()
	if fenceUnknown {
		// Only this explicit execution entry may claim the original gate. A
		// status request remains read-only, and a completed command wins first.
		observed, err := a.ExecutorReplacement(bound, workspace, principal, id)
		if err != nil || observed.State != "unknown" {
			return observed, err
		}
		lock.Lock()
		current, _, err := a.loadReplacement(bound, workspace, principal, id)
		if err == nil && current.Public.State == "unknown" {
			if current.Public.Stage != "uninstall" || current.Public.ReleasedAt != "" {
				err = errors.New("EXECUTOR_REPLACEMENT_STATE_CHANGED")
			} else {
				_, _, _, _, _, err = a.replacementOwner(bound, current)
			}
		}
		lock.Unlock()
		if err != nil || current.Public.State != "unknown" {
			return current.Public, err
		}
		terminal, err := fencer.FenceExecutorUninstall(bound, current.Scope)
		if err != nil {
			return current.Public, err
		}
		if err := a.acceptExecutorRetirement(bound, current, terminal); err != nil {
			return current.Public, err
		}
		return a.ExecutorReplacement(bound, workspace, principal, id)
	}
	if r.Public.Stage == "prepare" {
		return a.resumeReplacementPreparation(bound, r)
	}
	if r.Public.State == "failed" || r.Public.State == "closing" || r.Public.State == "retired" {
		lock.Lock()
		r, rev, err = a.loadReplacement(bound, workspace, principal, id)
		if err == nil {
			_, dr, _, pr, guards, e := a.replacementOwner(bound, r)
			err = e
			if err == nil {
				r.Public.State = "closing"
				if r.Public.Stage == "resources" && r.Public.ProofRef != "" {
					r.Public.State = "retired"
				}
				r.Public.ErrorCode = ""
				guards = append(guards, store.Doc{Kind: "device", ID: r.Public.DeviceID, Expected: &dr, ReadOnly: true}, store.Doc{Kind: "preparation", ID: r.Public.PreparationID, Workspace: workspace, Expected: &pr, ReadOnly: true})
				err = a.saveReplacement(bound, r, rev, guards, "device.executor_replacement_resumed")
			}
		}
		lock.Unlock()
		if err != nil {
			return r.Public, err
		}
	}
	if r.Public.State == "closing" {
		if a.PreparationSources != nil {
			var current contracts.Device
			var preparation contracts.PreparationRecord
			if _, err = a.Store.Get(bound, "device", r.Public.DeviceID, &current); err == nil {
				_, err = a.Store.GetInWorkspace(bound, "preparation", r.Public.PreparationID, workspace, &preparation)
			}
			if err == nil {
				err = a.PreparationSources.BeforeExecutorRetirement(bound, preparation, current, r.Scope)
			}
			if err != nil {
				return a.replacementFailure(ctx, r, "EXECUTOR_REPLACEMENT_CAPTURE_UNCONFIRMED", false)
			}
		}
		if err = a.closeReplacementLauncher(bound, r); err != nil {
			return a.replacementFailure(ctx, r, "EXECUTOR_REPLACEMENT_HOST_UNCONFIRMED", false)
		}
		lock.Lock()
		latest, rr, e := a.loadReplacement(bound, workspace, principal, id)
		if e == nil {
			_, dr, _, pr, guards, ownerErr := a.replacementOwner(bound, latest)
			e = ownerErr
			if e == nil {
				latest.Public.State, latest.Public.Stage = "uninstalling", "uninstall"
				guards = append(guards, store.Doc{Kind: "device", ID: latest.Public.DeviceID, Expected: &dr, ReadOnly: true}, store.Doc{Kind: "preparation", ID: latest.Public.PreparationID, Workspace: workspace, Expected: &pr, ReadOnly: true})
				e = a.saveReplacement(bound, latest, rr, guards, "device.executor_replacement_uninstalling")
				r = latest
			}
		}
		lock.Unlock()
		if e != nil {
			return r.Public, e
		}
		terminal, e := a.providers[r.Device.Platform].(providers.ExecutorReplacementAdapter).RetireExecutor(bound, r.Scope)
		if e != nil {
			var rejected *providers.AppRejected
			return a.replacementFailure(ctx, r, "EXECUTOR_RETIREMENT_UNCONFIRMED", !errors.As(e, &rejected))
		}
		if e = a.acceptExecutorRetirement(ctx, r, terminal); e != nil {
			return r.Public, e
		}
		r, _, err = a.loadReplacement(bound, workspace, principal, id)
		if err != nil {
			return r.Public, err
		}
	}
	if r.Public.State == "retired" {
		if a.PreparationSources != nil {
			lock.Lock()
			current, _, preparation, _, _, ownerErr := a.replacementOwner(bound, r)
			lock.Unlock()
			if ownerErr != nil {
				return r.Public, ownerErr
			}
			if err = a.PreparationSources.AfterExecutorRetirement(bound, preparation, current, r.Scope, r.Public.ProofRef); err != nil {
				return a.replacementFailure(ctx, r, "EXECUTOR_REPLACEMENT_RESOURCES_UNCONFIRMED", false)
			}
		}
		owned := providers.WithExecutorResourceRetirement(
			replacementContext(bound, id),
			r.Public.ReplacementID,
			r.Public.ProofRef,
		)
		if _, err = a.closePreparation(owned, workspace, r.Public.PreparationID, preparationClosure{retainBinding: true}, map[string]bool{}, nil); err != nil {
			return a.replacementFailure(ctx, r, "EXECUTOR_REPLACEMENT_RESOURCES_UNCONFIRMED", false)
		}
		lock.Lock()
		r, rev, err = a.loadReplacement(bound, workspace, principal, id)
		if err == nil {
			_, dr, _, pr, guards, ownerErr := a.replacementOwner(bound, r)
			err = ownerErr
			if err == nil {
				r.Public.State, r.Public.Stage = "preparing", "prepare"
				r.Public.ErrorCode = ""
				guards = append(guards, store.Doc{Kind: "device", ID: r.Public.DeviceID, Expected: &dr, ReadOnly: true}, store.Doc{Kind: "preparation", ID: r.Public.PreparationID, Workspace: workspace, Expected: &pr, ReadOnly: true})
				err = a.saveReplacement(bound, r, rev, guards, "device.executor_replacement_preparing")
			}
		}
		lock.Unlock()
		if err != nil {
			return r.Public, err
		}
		_, err = a.runPreparation(owned, r.Public.DeviceID, providers.Preparation{WorkspaceID: workspace, Artifact: r.Artifact, TestArtifact: r.TestArtifact}, "native", nil, false, nil)
		if err != nil {
			return a.replacementFailure(ctx, r, "EXECUTOR_REPLACEMENT_PREPARE_UNCONFIRMED", false)
		}
	}
	return a.ExecutorReplacement(ctx, workspace, principal, id)
}

func (a *Authority) closeReplacementLauncher(ctx context.Context, r executorReplacement) error {
	var prior contracts.PreparationRecord
	if _, err := a.Store.GetInWorkspace(ctx, "preparation", r.Public.PreparationID, r.Public.WorkspaceID, &prior); err != nil {
		return err
	}
	found := false
	for _, sourceKind := range []string{"native_launcher", "package_install_session"} {
		for _, resource := range prior.Resources {
			if resource.Kind != sourceKind {
				continue
			}
			if resource.Kind == "native_launcher" {
				found = true
			}
			if resource.OwnerScope != "studio" || resource.OwnerID != prior.PreparationID || resource.DeviceID != prior.DeviceID {
				return errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
			}
			if resource.Status == "closed" {
				if resource.ProofRef == "" {
					return errors.New("EXECUTOR_REPLACEMENT_HOST_UNCONFIRMED")
				}
				continue
			}
			proof, err := a.providers[r.Device.Platform].ClosePreparationResource(ctx, prior, resource)
			if err != nil || proof == "" {
				return errors.Join(errors.New("EXECUTOR_REPLACEMENT_HOST_UNCONFIRMED"), err)
			}
			lock := a.lane(r.Public.DeviceID)
			lock.Lock()
			_, dr, current, pr, guards, e := a.replacementOwner(ctx, r)
			if e == nil {
				found := false
				for i, x := range current.Resources {
					if x.ResourceID == resource.ResourceID && x.Kind == resource.Kind && x.OwnerID == current.PreparationID && x.DeviceID == current.DeviceID {
						x.Status, x.ProofRef, x.Reason = "closed", proof, ""
						current.Resources[i] = x
						resource = x
						found = true
					}
				}
				if !found {
					e = errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
				} else {
					current.State = "closing"
					current.UpdatedAt = store.Now()
					guards = append(guards, store.Doc{Kind: "device", ID: r.Public.DeviceID, ReadOnly: true, Expected: &dr}, store.Doc{Kind: "preparation", ID: current.PreparationID, Workspace: current.WorkspaceID, Value: current, Expected: &pr}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: current.WorkspaceID, Value: resource})
					e = a.Store.Batch(ctx, guards, "device.executor_replacement_host_closed", r.Public.DeviceID, map[string]any{"replacementId": r.Public.ReplacementID})
				}
			}
			lock.Unlock()
			if e != nil {
				return e
			}
		}
	}
	if !found {
		return errors.New("EXECUTOR_REPLACEMENT_HOST_RESOURCE_REQUIRED")
	}
	return nil
}
func (a *Authority) acceptExecutorRetirement(ctx context.Context, r executorReplacement, terminal providers.ExecutorRetirement) error {
	if !terminal.Terminal {
		return errors.New("EXECUTOR_RETIREMENT_UNCONFIRMED")
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	lock := a.lane(r.Public.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	current, rev, err := a.loadReplacement(persist, r.Public.WorkspaceID, r.Public.PrincipalID, r.Public.ReplacementID)
	if err != nil {
		return err
	}
	if current.Public.State == "retired" || current.Public.State == "completed" {
		return nil
	}
	if current.Public.State != "uninstalling" && current.Public.State != "unknown" {
		return errors.New("EXECUTOR_REPLACEMENT_STATE_CHANGED")
	}
	_, dr, prior, pr, guards, err := a.replacementOwner(persist, current)
	if err != nil {
		return err
	}
	guards = append(guards, store.Doc{Kind: "device", ID: r.Public.DeviceID, Expected: &dr, ReadOnly: true})
	current.Retirement = &terminal
	if terminal.ErrorCode != "" || terminal.Proof == "" {
		current.Public.State = "failed"
		current.Public.ErrorCode = terminal.ErrorCode
		if current.Public.ErrorCode == "" {
			current.Public.ErrorCode = "EXECUTOR_RETIREMENT_UNCONFIRMED"
		}
		// A complete platform failure is not a lost receipt. Keep the device
		// fenced, but allow a new, explicitly reviewed plan for this generation.
		guards[0].ReadOnly, guards[0].Delete = false, true
		current.Public.ReleasedAt = store.Now()
		guards = append(guards, replacementAttention(prior, pr, current.Public.ErrorCode))
		return a.saveReplacement(persist, current, rev, guards, "device.executor_replacement_failed")
	}
	found := false
	for i, res := range prior.Resources {
		if (res.Kind == "native_launcher" || res.Kind == "package_install_session") && (res.Status != "closed" || res.ProofRef == "") {
			return errors.New("EXECUTOR_REPLACEMENT_HOST_UNCONFIRMED")
		}
		if res.Kind == "android_native_process" && r.Device.Platform == "android" || res.Kind == "harmony_native_process" && r.Device.Platform == "harmony" {
			if res.OwnerID != prior.PreparationID || res.DeviceID != prior.DeviceID {
				return errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
			}
			res.Status, res.ProofRef, res.Reason = "closed", terminal.Proof, "explicit executor package retirement; original input effects unchanged"
			prior.Resources[i] = res
			found = true
			guards = append(guards, store.Doc{Kind: "closure", ID: res.ResourceID, Workspace: prior.WorkspaceID, Value: res})
		}
	}
	if !found {
		return errors.New("EXECUTOR_REPLACEMENT_NATIVE_RESOURCE_REQUIRED")
	}
	prior.State = "closing"
	prior.UpdatedAt = store.Now()
	guards = append(guards, store.Doc{Kind: "preparation", ID: prior.PreparationID, Workspace: prior.WorkspaceID, Value: prior, Expected: &pr})
	current.Public.State, current.Public.Stage, current.Public.ProofRef, current.Public.ErrorCode = "retired", "resources", terminal.Proof, ""
	return a.saveReplacement(persist, current, rev, guards, "device.executor_replacement_retired")
}

// Read only the original platform job. A late receipt can establish retirement,
// but this query never closes another resource, uninstalls, or starts preparation.
func (a *Authority) ExecutorReplacement(ctx context.Context, workspace, principal, id string) (contracts.ExecutorReplacement, error) {
	r, _, err := a.loadReplacement(ctx, workspace, principal, id)
	if err != nil {
		return r.Public, err
	}
	if r.Public.State == "uninstalling" || r.Public.State == "unknown" {
		terminal, e := a.providers[r.Device.Platform].(providers.ExecutorReplacementAdapter).InspectExecutorRetirement(ctx, r.Scope)
		if e != nil {
			return r.Public, nil
		}
		if terminal.Terminal {
			if e = a.acceptExecutorRetirement(ctx, r, terminal); e != nil {
				return r.Public, e
			}
			r, _, err = a.loadReplacement(ctx, workspace, principal, id)
		}
	}
	if err == nil && (r.Public.State == "preparing" || r.Public.State == "failed" && r.Public.Stage == "prepare") {
		var prepared contracts.PreparationRecord
		pr, e := a.Store.GetInWorkspace(ctx, "preparation", r.Public.NewPreparationID, workspace, &prepared)
		if e == nil && prepared.State == "completed" && prepared.DeviceID == r.Public.DeviceID && r.matchesProducts(prepared) {
			lock := a.lane(r.Public.DeviceID)
			lock.Lock()
			defer lock.Unlock()
			current, rr, e := a.loadReplacement(ctx, workspace, principal, id)
			if e != nil {
				return r.Public, e
			}
			var d contracts.Device
			dr, e := a.Store.Get(ctx, "device", r.Public.DeviceID, &d)
			if e != nil {
				return r.Public, e
			}
			if d.PreparationID != prepared.PreparationID || d.SessionID != prepared.CandidateDevice.SessionID || d.PlatformIdentityRef != r.Public.PlatformIdentityRef {
				return r.Public, errors.New("EXECUTOR_REPLACEMENT_OWNER_CHANGED")
			}
			guards, e := a.replacementGuard(replacementContext(ctx, id), d.DeviceID)
			if e != nil || len(guards) != 1 {
				return r.Public, errors.New("EXECUTOR_REPLACEMENT_OWNER_CHANGED")
			}
			guards[0].ReadOnly = false
			guards[0].Delete = true
			guards = append(guards, store.Doc{Kind: "device", ID: d.DeviceID, Expected: &dr, ReadOnly: true}, store.Doc{Kind: "preparation", ID: prepared.PreparationID, Workspace: workspace, Expected: &pr, ReadOnly: true})
			current.Public.State, current.Public.ErrorCode, current.Public.ReleasedAt = "completed", "", store.Now()
			return current.Public, a.saveReplacement(ctx, current, rr, guards, "device.executor_replacement_completed")
		}
	}
	return r.Public, err
}

// A child FULL record is the installation admission boundary. Its absence
// permits the same frozen child ID to enter the unique preparation writer.
// Once present, recovery can only inspect it or explicitly close its resources.
func (a *Authority) resumeReplacementPreparation(ctx context.Context, r executorReplacement) (contracts.ExecutorReplacement, error) {
	current, err := a.ExecutorReplacement(ctx, r.Public.WorkspaceID, r.Public.PrincipalID, r.Public.ReplacementID)
	if err != nil || current.State == "completed" {
		return current, err
	}
	var child contracts.PreparationRecord
	_, err = a.Store.GetInWorkspace(ctx, "preparation", r.Public.NewPreparationID, r.Public.WorkspaceID, &child)
	owned := replacementContext(ctx, r.Public.ReplacementID)
	if errors.Is(err, store.ErrNotFound) {
		lock := a.lane(r.Public.DeviceID)
		lock.Lock()
		latest, rev, e := a.loadReplacement(ctx, r.Public.WorkspaceID, r.Public.PrincipalID, r.Public.ReplacementID)
		if e == nil {
			_, dr, _, pr, guards, ownerErr := a.replacementOwner(ctx, latest)
			e = ownerErr
			if e == nil {
				latest.Public.State, latest.Public.ErrorCode = "preparing", ""
				guards = append(guards, store.Doc{Kind: "device", ID: r.Public.DeviceID, Expected: &dr, ReadOnly: true}, store.Doc{Kind: "preparation", ID: r.Public.PreparationID, Workspace: r.Public.WorkspaceID, Expected: &pr, ReadOnly: true})
				e = a.saveReplacement(ctx, latest, rev, guards, "device.executor_replacement_preparing")
			}
		}
		lock.Unlock()
		if e != nil {
			return current, e
		}
		_, err = a.runPreparation(owned, r.Public.DeviceID, providers.Preparation{WorkspaceID: r.Public.WorkspaceID, Artifact: r.Artifact, TestArtifact: r.TestArtifact}, "native", nil, false, nil)
		if err != nil {
			return a.replacementFailure(ctx, r, "EXECUTOR_REPLACEMENT_PREPARE_UNCONFIRMED", false)
		}
		return a.ExecutorReplacement(ctx, r.Public.WorkspaceID, r.Public.PrincipalID, r.Public.ReplacementID)
	}
	if err != nil {
		return current, err
	}
	if child.DeviceID != r.Public.DeviceID || child.PreparationID != r.Public.NewPreparationID || !r.matchesProducts(child) {
		return current, errors.New("EXECUTOR_REPLACEMENT_CHILD_MISMATCH")
	}
	if _, err = a.closePreparation(owned, r.Public.WorkspaceID, child.PreparationID, preparationClosure{retainBinding: true}, map[string]bool{}, nil); err != nil {
		return a.replacementFailure(ctx, r, "EXECUTOR_REPLACEMENT_CHILD_CLOSURE_UNCONFIRMED", false)
	}
	lock := a.lane(r.Public.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	latest, rev, err := a.loadReplacement(ctx, r.Public.WorkspaceID, r.Public.PrincipalID, r.Public.ReplacementID)
	if err != nil {
		return current, err
	}
	var d contracts.Device
	dr, err := a.Store.Get(ctx, "device", r.Public.DeviceID, &d)
	if err != nil {
		return current, err
	}
	cr, err := a.Store.GetInWorkspace(ctx, "preparation", child.PreparationID, r.Public.WorkspaceID, &child)
	if err != nil {
		return current, err
	}
	if d.PlatformIdentityRef != r.Public.PlatformIdentityRef || d.PreparationID != child.PreparationID || d.HoldID != "" || d.ActiveInputID != "" || !d.Fenced || child.State != "resources_closed" {
		return current, errors.New("EXECUTOR_REPLACEMENT_OWNER_CHANGED")
	}
	guards, err := a.replacementGuard(owned, d.DeviceID)
	if err != nil || len(guards) != 1 {
		return current, errors.New("EXECUTOR_REPLACEMENT_OWNER_CHANGED")
	}
	guards[0].ReadOnly, guards[0].Delete = false, true
	guards = append(guards, store.Doc{Kind: "device", ID: d.DeviceID, Expected: &dr, ReadOnly: true}, store.Doc{Kind: "preparation", ID: child.PreparationID, Workspace: child.WorkspaceID, Expected: &cr, ReadOnly: true})
	latest.Public.State, latest.Public.ErrorCode, latest.Public.ReleasedAt = "failed", "EXECUTOR_REPLACEMENT_CHILD_CLOSED", store.Now()
	return latest.Public, a.saveReplacement(ctx, latest, rev, guards, "device.executor_replacement_ended")
}

// The provider planner is the authority for the actual product roles. A new
// replacement freezes these entries, never another preparation's files.
func replacementProducts(planned contracts.PreparationRecord) ([]providers.ProductEntry, error) {
	if planned.BaseDevice.Platform != "harmony" {
		return nil, nil
	}
	raw, err := json.Marshal(planned.Parameters["productEntries"])
	var products []providers.ProductEntry
	if err != nil || contracts.DecodeJSON(raw, &products) != nil || len(products) != 2 {
		return nil, errors.New("EXECUTOR_REPLACEMENT_PRODUCTS_INVALID")
	}
	for i, role := range []string{"artifact.hap", "test-artifact.hap"} {
		if products[i].Path != role || products[i].Directory || products[i].Link != "" || products[i].Hash == "" {
			return nil, errors.New("EXECUTOR_REPLACEMENT_PRODUCTS_INVALID")
		}
	}
	if products[0].Hash != providers.Parameter(planned, "artifactHash") || products[1].Hash != providers.Parameter(planned, "testArtifactHash") {
		return nil, errors.New("EXECUTOR_REPLACEMENT_PRODUCTS_INVALID")
	}
	return products, nil
}
func (r executorReplacement) matchesProducts(planned contracts.PreparationRecord) bool {
	if providers.Parameter(planned, "artifactHash") != r.Public.ArtifactHash {
		return false
	}
	if r.Device.Platform == "android" {
		return r.TestArtifact == "" && r.Public.TestArtifactHash == ""
	}
	products, err := replacementProducts(planned)
	return err == nil && r.TestArtifact != "" && r.Public.TestArtifactHash != "" && providers.Parameter(planned, "testArtifactHash") == r.Public.TestArtifactHash && reflect.DeepEqual(products, r.Products)
}
func (r executorReplacement) checkArtifacts() error {
	files := []string{r.Artifact}
	hashes := []string{r.Public.ArtifactHash}
	if r.Device.Platform == "harmony" {
		if r.TestArtifact == "" || r.Public.TestArtifactHash == "" || len(r.Products) != 2 {
			return errors.New("EXECUTOR_REPLACEMENT_PRODUCTS_INVALID")
		}
		files = append(files, r.TestArtifact)
		hashes = append(hashes, r.Public.TestArtifactHash)
	}
	var prior os.FileInfo
	for i, path := range files {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || prior != nil && os.SameFile(prior, info) {
			return errors.New("EXECUTOR_REPLACEMENT_ARTIFACT_CHANGED")
		}
		hash, err := providers.ArtifactHash(path)
		if err != nil || hash != hashes[i] {
			return errors.New("EXECUTOR_REPLACEMENT_ARTIFACT_CHANGED")
		}
		if r.Device.Platform == "harmony" && (r.Products[i].Hash != hash || r.Products[i].Mode != uint32(info.Mode().Perm()&0700)) {
			return errors.New("EXECUTOR_REPLACEMENT_ARTIFACT_CHANGED")
		}
		prior = info
	}
	return nil
}
