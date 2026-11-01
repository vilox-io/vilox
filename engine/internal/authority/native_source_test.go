package authority

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

// Exercises real Authority admissions/SQLite checkpoints. This fixture models
// the gated lifecycle port only; it is never evidence of device acceptance.
type lifecycleFixture struct {
	evidence map[string][]byte
	providers.Provider
	a                                       *Authority
	mu                                      sync.Mutex
	spec                                    providers.LifecycleSourceSpec
	binding                                 providers.LifecycleSourceBinding
	prepares, dispatches, inspects, retires int
	dispatched, retired                     bool
	prepare                                 func(context.Context, providers.LifecycleSourceSpec) (providers.LifecycleSourceBinding, error)
	dispatch                                func(context.Context, providers.LifecycleSourceBinding) error
	inspect                                 func(context.Context, providers.LifecycleSourceBinding) (providers.LifecycleSourceInspection, error)
	retire                                  func(context.Context, providers.LifecycleSourceBinding) error
}

func (p *lifecycleFixture) ValidateInstallArtifact(context.Context, contracts.Device, string, string) error {
	return nil
}
func (p *lifecycleFixture) PrepareLifecycle(ctx context.Context, s providers.LifecycleSourceSpec) (providers.LifecycleSourceBinding, error) {
	p.mu.Lock()
	p.prepares++
	p.spec = copyLifecycleSpec(s)
	p.mu.Unlock()
	if p.prepare != nil {
		return p.prepare(ctx, s)
	}
	return p.prepared(ctx, s)
}
func (p *lifecycleFixture) prepared(ctx context.Context, s providers.LifecycleSourceSpec) (providers.LifecycleSourceBinding, error) {
	var recorded nativeLifecycleSource
	if _, err := p.a.Store.GetInWorkspace(ctx, "native_lifecycle_source", s.Command.RequestID, s.WorkspaceID, &recorded); err != nil {
		return providers.LifecycleSourceBinding{}, err
	}
	if recorded.Phase != "preparing" || recorded.Artifact.State != "owned" || recorded.Artifact.Hash == "" || !reflect.DeepEqual(recorded.Spec, s) {
		return providers.LifecycleSourceBinding{}, errors.New("MISSING_ORIGINAL_ARTIFACT_CHECKPOINT")
	}
	deadline, ok := ctx.Deadline()
	frozen, _ := time.Parse(time.RFC3339Nano, s.Deadline)
	if !ok || !deadline.Equal(frozen) {
		return providers.LifecycleSourceBinding{}, errors.New("RENEWED_LIFECYCLE_DEADLINE")
	}
	b := providers.LifecycleSourceBinding{Spec: copyLifecycleSpec(s), Kind: "fixture-owned-source", Ready: true, State: map[string]string{"artifactPath": recorded.Artifact.Path, "artifactHash": recorded.Artifact.Hash, "artifactSize": strconv.FormatInt(recorded.Artifact.Size, 10)}}
	p.mu.Lock()
	p.binding = copyLifecycleBinding(b)
	p.mu.Unlock()
	return b, nil
}
func (p *lifecycleFixture) DispatchLifecycle(ctx context.Context, b providers.LifecycleSourceBinding) error {
	p.mu.Lock()
	p.dispatches++
	retired := p.retired
	p.mu.Unlock()
	if retired {
		return errors.New("SOURCE_GATE_RETIRED")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var recorded nativeLifecycleSource
	if _, err := p.a.Store.GetInWorkspace(ctx, "native_lifecycle_source", b.Spec.Command.RequestID, b.Spec.WorkspaceID, &recorded); err != nil {
		return err
	}
	if recorded.Phase != "permitted" || !reflect.DeepEqual(recorded.Binding, b) {
		return errors.New("MISSING_DURABLE_DISPATCH_PERMIT")
	}
	if p.dispatch != nil {
		return p.dispatch(ctx, b)
	}
	p.mu.Lock()
	p.dispatched = true
	p.mu.Unlock()
	return nil
}
func lifecycleFixtureReceipt(b providers.LifecycleSourceBinding) contracts.Receipt {
	c := b.Spec.Command
	return contracts.Receipt{InputID: c.RequestID, PayloadHash: b.Spec.RequestHash, Epoch: b.Spec.Device.Epoch, SessionID: b.Spec.Device.SessionID, Outcome: "native_settled_ok", Source: "verified_tool_receipt", TerminalBasis: "original tool callback and exact producer exit", At: "2026-10-23T12:00:00Z"}
}
func (p *lifecycleFixture) InspectLifecycle(ctx context.Context, b providers.LifecycleSourceBinding) (providers.LifecycleSourceInspection, error) {
	p.mu.Lock()
	p.inspects++
	dispatched := p.dispatched
	p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return providers.LifecycleSourceInspection{}, err
	}
	if p.inspect != nil {
		return p.inspect(ctx, b)
	}
	snapshot := providers.LifecycleSourceInspection{Binding: copyLifecycleBinding(b), ProducerClosed: dispatched, Evidence: p.evidence}
	if dispatched {
		r := lifecycleFixtureReceipt(b)
		snapshot.Receipt = &r
	}
	return snapshot, nil
}
func (p *lifecycleFixture) RetireLifecycle(ctx context.Context, b providers.LifecycleSourceBinding) (providers.LifecycleSourceInspection, error) {
	if p.retire != nil {
		if err := p.retire(ctx, b); err != nil {
			return providers.LifecycleSourceInspection{}, err
		}
		// This hook models an already-running platform cleanup that genuinely
		// returns completion after caller cancellation, not synthetic stopping.
		ctx = context.WithoutCancel(ctx)
	}
	if err := ctx.Err(); err != nil {
		return providers.LifecycleSourceInspection{}, err
	}
	if p.evidence != nil {
		var stored nativeLifecycleSource
		if _, err := p.a.Store.GetInWorkspace(ctx, "native_lifecycle_source", b.Spec.Command.RequestID, b.Spec.WorkspaceID, &stored); err != nil {
			return providers.LifecycleSourceInspection{}, err
		}
		if stored.Inspection == nil || !reflect.DeepEqual(stored.Inspection.Evidence, p.evidence) {
			return providers.LifecycleSourceInspection{}, errors.New("ORIGINAL_SOURCE_EVIDENCE_NOT_CHECKPOINTED")
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.retires++
	p.retired = true
	snapshot := providers.LifecycleSourceInspection{Binding: copyLifecycleBinding(b), ProducerClosed: true, MaterialClosed: true, RetirementProof: "retired-original-gate:" + b.Spec.SourceID}
	if p.dispatched {
		r := lifecycleFixtureReceipt(b)
		snapshot.Receipt = &r
	}
	return snapshot, nil
}
func setupLifecycle(t *testing.T) (*Authority, *lifecycleFixture, contracts.Hold, string) {
	t.Helper()
	a, base, h := setup(t)
	ctx := context.Background()
	if err := a.Release(ctx, "w", h.HoldID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Prepare(ctx, h.DeviceID, providers.Preparation{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	var acquireErr error
	h, acquireErr = a.Acquire(ctx, "w", h.DeviceID, "owner", "manual")
	if acquireErr != nil {
		t.Fatal(acquireErr)
	}
	root := t.TempDir()
	path := filepath.Join(root, "source.apk")
	if err := os.WriteFile(path, []byte("immutable package bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	var ws contracts.Workspace
	if _, err := a.Store.Get(ctx, "workspace", "w", &ws); err != nil {
		t.Fatal(err)
	}
	ws.Root = root
	if err := a.Store.Put(ctx, "workspace", "w", "w", ws); err != nil {
		t.Fatal(err)
	}
	d, err := a.Device(ctx, h.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	d.Capabilities["install"] = contracts.Capability{Status: "available", CertaintyMode: "verified_tool_receipt"}
	d.Capabilities["reset.reinstall"] = contracts.Capability{Status: "available", CertaintyMode: "verified_tool_receipt"}
	if err = a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	p := &lifecycleFixture{Provider: base, a: a}
	a.providers["android"] = p
	return a, p, h, path
}
func lifecycleInput(t *testing.T, a *Authority, h contracts.Hold, path, id string) (contracts.NativeInput, error) {
	t.Helper()
	return a.Input(context.Background(), "w", h.HoldID, "", id, "install", map[string]any{"app": "dev.vilox.fixture", "artifact": path}, "")
}
func TestLifecycleSourceCheckpointsAndSameSourceSettlement(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	i, err := lifecycleInput(t, a, h, path, "source-checkpoints")
	if err != nil || i.Settlement != "settled_ok" {
		t.Fatal(i, err)
	}
	s, err := a.nativeLifecycleSource(context.Background(), "w", i)
	if err != nil || s.Phase != "closed" || s.Artifact.State != "owned" {
		t.Fatal(s, err)
	}
	if p.prepares != 1 || p.dispatches != 1 || p.retires != 1 || p.inspects != 2 {
		t.Fatal(p.prepares, p.dispatches, p.retires, p.inspects)
	}
	if s.Spec.Command.Params["artifact"] == path || i.Payload.(map[string]any)["artifact"] != path {
		t.Fatal("author path was not separated from owned execution snapshot", s, i)
	}
	if _, err = os.Stat(s.Artifact.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("closed material still present", err)
	}
	d, _ := a.Device(context.Background(), h.DeviceID)
	if d.Fenced || d.ActiveInputID != "" {
		t.Fatal(d)
	}
	again, err := lifecycleInput(t, a, h, path, i.InputID)
	if err != nil || !reflect.DeepEqual(again, i) || p.dispatches != 1 {
		t.Fatal("ID query repeated an effect", again, err)
	}
}
func TestLifecycleSourcePrepareCheckpointFailureNeverPermits(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	if _, err := a.Store.DB.Exec(`CREATE TRIGGER fail_lifecycle BEFORE INSERT ON events WHEN NEW.kind='input.lifecycle_prepared' BEGIN SELECT RAISE(ABORT,'injected lifecycle checkpoint failure'); END;`); err != nil {
		t.Fatal(err)
	}
	i, err := lifecycleInput(t, a, h, path, "failed-checkpoint")
	if err == nil || !lifecycleOutcomeUnresolved(i) || p.dispatches != 0 || p.retires != 1 {
		t.Fatal(i, err, p.dispatches, p.retires)
	}
	var saved nativeLifecycleSource
	if _, err = a.Store.Get(context.Background(), "native_lifecycle_source", i.InputID, &saved); err != nil || saved.Phase == "permitted" {
		t.Fatal(saved, err)
	}
	if saved.Artifact.Hash == "" {
		t.Fatal("artifact checkpoint was not durable before prepare")
	}
}
func TestLifecycleSourceRejectsChangedSpecAndFrozenMaterial(t *testing.T) {
	for _, changed := range []string{"owner", "package", "device", "hash", "size"} {
		t.Run(changed, func(t *testing.T) {
			a, p, h, path := setupLifecycle(t)
			p.prepare = func(ctx context.Context, s providers.LifecycleSourceSpec) (providers.LifecycleSourceBinding, error) {
				b, err := p.prepared(ctx, s)
				if err != nil {
					return b, err
				}
				switch changed {
				case "owner":
					b.Spec.OwnerID = "other"
				case "package":
					b.Spec.Command.Params["app"] = "other.app"
				case "device":
					b.Spec.Device.DeviceID = "other"
				case "hash":
					b.State["artifactHash"] = "other"
				case "size":
					b.State["artifactSize"] = "999"
				}
				return b, nil
			}
			i, err := lifecycleInput(t, a, h, path, "changed-"+changed)
			if err == nil || p.dispatches != 0 || !lifecycleOutcomeUnresolved(i) {
				t.Fatal(i, err, p.dispatches)
			}
		})
	}
}
func TestLifecycleSourceLostDispatchAcknowledgementIsNotReplayed(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	p.dispatch = func(context.Context, providers.LifecycleSourceBinding) error {
		p.mu.Lock()
		p.dispatched = true
		p.mu.Unlock()
		return errors.New("lost carrier response")
	}
	i, err := lifecycleInput(t, a, h, path, "lost-dispatch")
	if err != nil || i.Settlement != "settled_ok" || p.dispatches != 1 {
		t.Fatal(i, err, p.dispatches)
	}
}
func TestLifecycleSourceStopCancelsPreparingAndRetiresSameGate(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	entered := make(chan struct{})
	p.prepare = func(ctx context.Context, s providers.LifecycleSourceSpec) (providers.LifecycleSourceBinding, error) {
		b, err := p.prepared(ctx, s)
		if err != nil {
			return b, err
		}
		close(entered)
		<-ctx.Done()
		return b, ctx.Err()
	}
	done := make(chan contracts.NativeInput, 1)
	go func() { i, _ := lifecycleInput(t, a, h, path, "cancel-preparing"); done <- i }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("prepare did not enter")
	}
	stopctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := a.Stop(stopctx, "w", capturedDevice(t, a, stopctx, h.DeviceID)); err != nil {
		t.Fatal(err)
	}
	i := <-done
	s, err := a.nativeLifecycleSource(context.Background(), "w", i)
	if err != nil || s.Phase != "closed" || p.dispatches != 0 || !a.releaseResolved(context.Background(), i) {
		// Stop can persist closure after the original call returned its snapshot.
		_, _ = a.Store.Get(context.Background(), "input", i.InputID, &i)
		if err != nil || s.Phase != "closed" || !a.releaseResolved(context.Background(), i) {
			t.Fatal(i, s, err, p.dispatches)
		}
	}
	if err := p.DispatchLifecycle(context.Background(), s.Binding); err == nil {
		t.Fatal("retired gate accepted a late dispatcher")
	}
}
func TestLifecycleSourceOriginalDeadlineCannotRenew(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	a.SetSettleTimeoutForTest(2 * time.Second)
	p.prepare = func(ctx context.Context, s providers.LifecycleSourceSpec) (providers.LifecycleSourceBinding, error) {
		b, err := p.prepared(ctx, s)
		if err != nil {
			return b, err
		}
		<-ctx.Done()
		return b, ctx.Err()
	}
	i, err := lifecycleInput(t, a, h, path, "fixed-deadline")
	if err == nil || !lifecycleOutcomeUnresolved(i) || p.dispatches != 0 {
		t.Fatal(i, err, p.dispatches)
	}
	if err = a.CheckShutdown(); err != nil {
		t.Fatal("expired call was detached", err)
	}
}
func TestLifecycleSourceIntermediateSnapshotWaitsWithoutRedispatch(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	p.inspect = func(ctx context.Context, b providers.LifecycleSourceBinding) (providers.LifecycleSourceInspection, error) {
		p.mu.Lock()
		n := p.inspects
		p.mu.Unlock()
		snapshot := providers.LifecycleSourceInspection{Binding: b}
		if n > 1 {
			r := lifecycleFixtureReceipt(b)
			snapshot.Receipt = &r
			snapshot.ProducerClosed = true
		}
		return snapshot, nil
	}
	i, err := lifecycleInput(t, a, h, path, "pending-once")
	if err != nil || i.Settlement != "settled_ok" || p.dispatches != 1 || p.inspects != 3 {
		t.Fatal(i, err, p.dispatches, p.inspects)
	}
}
func TestLifecycleSourceRecoverNeverPreparesOrDispatches(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	p.prepare = func(ctx context.Context, s providers.LifecycleSourceSpec) (providers.LifecycleSourceBinding, error) {
		b, err := p.prepared(ctx, s)
		return b, errors.Join(err, errors.New("lost prepare response"))
	}
	i, _ := lifecycleInput(t, a, h, path, "recover-source")
	// Model an unresolved source checkpoint surviving a stopped host, including
	// a missing returned binding. This alters only this isolated test database.
	var source nativeLifecycleSource
	if _, err := a.Store.Get(context.Background(), "native_lifecycle_source", i.InputID, &source); err != nil {
		t.Fatal(err)
	}
	source.Phase = "preparing"
	source.Inspection = nil
	source.Binding = providers.LifecycleSourceBinding{Spec: source.Spec}
	source.Artifact.State = "absent" // Original live cleanup already removed it.
	if err := a.Store.Batch(context.Background(), []store.Doc{{Kind: "native_lifecycle_source", ID: i.InputID, Workspace: "w", Value: source}, {Kind: "closure", ID: lifecycleClosureID(i.InputID), Workspace: "w", Value: source.closure()}}, "test.crash", i.InputID, nil); err != nil {
		t.Fatal(err)
	}
	before := p.prepares
	if err := a.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p.prepares != before || p.dispatches != 0 {
		t.Fatal("recovery replayed source", p.prepares, p.dispatches)
	}
	d, _ := a.Device(context.Background(), h.DeviceID)
	if !d.Fenced {
		t.Fatal("recovery lost original owner fence")
	}
}
func TestLifecycleSourceClosureRejectsChangedOwnerAndMaterialConflict(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	i, err := lifecycleInput(t, a, h, path, "closed-proof")
	if err != nil {
		t.Fatal(err)
	}
	var s nativeLifecycleSource
	if _, err = a.Store.Get(context.Background(), "native_lifecycle_source", i.InputID, &s); err != nil {
		t.Fatal(err)
	}
	s.Spec.OwnerID = "wrong-owner"
	if err = a.Store.Put(context.Background(), "native_lifecycle_source", i.InputID, "w", s); err != nil {
		t.Fatal(err)
	}
	if _, err = a.nativeLifecycleSource(context.Background(), "w", i); err == nil {
		t.Fatal("wrong owner source accepted")
	}
	conflict := filepath.Join(t.TempDir(), "conflict.apk")
	if err = os.WriteFile(conflict, []byte("other owner"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = closeNativeLifecycleArtifact(nativeLifecycleArtifact{Path: conflict, State: "conflict"}); err == nil {
		t.Fatal("conflicting existing material removed")
	}
	data, _ := os.ReadFile(conflict)
	if string(data) != "other owner" {
		t.Fatal("another file was removed")
	}
	_ = p
}
func TestLifecycleSourceResetRetainsOneCompositeCommand(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	i, err := a.Input(context.Background(), "w", h.HoldID, "", "composite-reset", "reset", map[string]any{"app": "dev.vilox.fixture", "artifact": path, "mode": "reinstall"}, "")
	if err != nil || i.Settlement != "settled_ok" || p.spec.Command.Operation != "reset" || p.spec.Command.Params["mode"] != "reinstall" || p.prepares != 1 || p.dispatches != 1 {
		t.Fatal(i, err, p.spec)
	}
	encoded, _ := json.Marshal(i.Payload)
	if string(encoded) == "null" {
		t.Fatal("author payload lost")
	}
}

func TestLifecycleSourcePermitPersistenceFailureHasNoEffect(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	if _, err := a.Store.DB.Exec(`CREATE TRIGGER fail_lifecycle_permit BEFORE INSERT ON events WHEN NEW.kind='input.lifecycle_permitted' BEGIN SELECT RAISE(ABORT,'injected permit failure'); END;`); err != nil {
		t.Fatal(err)
	}
	i, err := lifecycleInput(t, a, h, path, "failed-permit")
	if err == nil || p.dispatches != 0 || !lifecycleOutcomeUnresolved(i) {
		t.Fatal(i, err, p.dispatches)
	}
	var source nativeLifecycleSource
	if _, err = a.Store.Get(context.Background(), "native_lifecycle_source", i.InputID, &source); err != nil {
		t.Fatal(err)
	}
	if source.Phase == "permitted" {
		t.Fatal("failed transaction granted a permit")
	}
}

func TestLifecycleSourceMaterialCheckpointFailureNeverPrepares(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	if _, err := a.Store.DB.Exec(`CREATE TRIGGER fail_lifecycle_material BEFORE INSERT ON events WHEN NEW.kind='input.lifecycle_artifact' BEGIN SELECT RAISE(ABORT,'injected artifact checkpoint failure'); END;`); err != nil {
		t.Fatal(err)
	}
	i, err := lifecycleInput(t, a, h, path, "failed-artifact")
	if err == nil || p.prepares != 0 || p.dispatches != 0 || !lifecycleOutcomeUnresolved(i) {
		t.Fatal(i, err, p.prepares, p.dispatches)
	}
	var source nativeLifecycleSource
	if _, err = a.Store.Get(context.Background(), "native_lifecycle_source", i.InputID, &source); err != nil {
		t.Fatal(err)
	}
	if source.Artifact.State != "creating" || source.Artifact.Hash != "" {
		t.Fatal("failed checkpoint leaked committed identity", source)
	}
	if err = closeNativeLifecycleArtifact(source.Artifact); err == nil {
		t.Fatal("unconfirmed creating file was adopted after failure")
	}
}

func TestLifecycleSourcePolicyAndOwnerChangeBeforePermit(t *testing.T) {
	for _, change := range []string{"workspace", "hold", "device"} {
		t.Run(change, func(t *testing.T) {
			a, p, h, path := setupLifecycle(t)
			p.prepare = func(ctx context.Context, s providers.LifecycleSourceSpec) (providers.LifecycleSourceBinding, error) {
				b, err := p.prepared(ctx, s)
				if err != nil {
					return b, err
				}
				switch change {
				case "workspace":
					var ws contracts.Workspace
					_, err = a.Store.Get(ctx, "workspace", "w", &ws)
					if err == nil {
						ws.Apps = map[string]string{"android": "other.app"}
						err = a.Store.Put(ctx, "workspace", "w", "w", ws)
					}
				case "hold":
					changed := h
					changed.State = "needs_attention"
					err = a.Store.Put(ctx, "hold", h.HoldID, "w", changed)
				case "device":
					d, readErr := a.Device(ctx, h.DeviceID)
					err = readErr
					if err == nil {
						d.SessionID = "another-provider"
						err = a.Store.Put(ctx, "device", d.DeviceID, "", d)
					}
				}
				return b, err
			}
			i, err := lifecycleInput(t, a, h, path, "invalidated-"+change)
			if err == nil || p.dispatches != 0 || !lifecycleOutcomeUnresolved(i) {
				t.Fatal(i, err, p.dispatches)
			}
		})
	}
}

func TestLifecycleSourceUnknownRetirementPreservesOutcomeAndReconciles(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	a.SetSettleTimeoutForTest(2 * time.Second)
	p.dispatch = func(context.Context, providers.LifecycleSourceBinding) error {
		return errors.New("unconfirmed original dispatch")
	}
	i, err := lifecycleInput(t, a, h, path, "unknown-effect")
	if err == nil || !lifecycleOutcomeUnresolved(i) || p.dispatches != 1 {
		t.Fatal(i, err, p.dispatches)
	}
	stopctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err = a.Stop(stopctx, "w", capturedDevice(t, a, stopctx, h.DeviceID)); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Store.Get(context.Background(), "input", i.InputID, &i); err != nil {
		t.Fatal(err)
	}
	if !lifecycleOutcomeUnresolved(i) || i.Receipt.InputID != "" || i.ReleaseProofRef == "" || !a.releaseResolved(context.Background(), i) {
		t.Fatal("retirement fabricated an effect outcome", i)
	}
	if _, err = a.ResumeExecution(stopctx, "w", capturedDevice(t, a, stopctx, h.DeviceID)); err != nil {
		t.Fatal(err)
	}
	if err = a.Release(stopctx, "w", h.HoldID); err != nil {
		t.Fatal(err)
	}
	var final contracts.NativeInput
	if _, err = a.Store.Get(context.Background(), "input", i.InputID, &final); err != nil {
		t.Fatal(err)
	}
	if final.Settlement != i.Settlement || final.Receipt.InputID != "" {
		t.Fatal("reconciliation rewrote original unknown history", final)
	}
}

func TestLifecycleSourceFrozenDefinitionAssetKeepsOriginalScope(t *testing.T) {
	a, _, h, path := setupLifecycle(t)
	ctx := context.Background()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(content)
	digest := hex.EncodeToString(hash[:])
	assetPath := filepath.Join(a.Store.Root, "install-assets", digest+".apk")
	if err = os.MkdirAll(filepath.Dir(assetPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(assetPath, content, 0400); err != nil {
		t.Fatal(err)
	}
	h.OwnerKind = "run"
	h.OwnerID = "source-run"
	run := contracts.Run{RunID: h.OwnerID, WorkspaceID: "w", DefinitionHash: "definition"}
	definition := workersup.Definition{DefinitionHash: "definition", WorkspaceID: "w", Config: map[string]any{"frozenInstallArtifacts": []map[string]any{{"platform": "android", "runtimeKinds": []string{"physical", "simulator"}, "sha256": digest, "extension": ".apk", "size": strconv.Itoa(len(content))}}}}
	if err = a.Store.Batch(ctx, []store.Doc{{Kind: "run", ID: run.RunID, Workspace: "w", Value: run}, {Kind: "definition", ID: definition.DefinitionHash, Workspace: "w", Value: definition}}, "test.definition", "", nil); err != nil {
		t.Fatal(err)
	}
	d, _ := a.Device(ctx, h.DeviceID)
	d.Kind = "simulator"
	s := nativeLifecycleSource{Spec: providers.LifecycleSourceSpec{WorkspaceID: "w", Device: d}, Artifact: nativeLifecycleArtifact{Path: filepath.Join(a.Store.Root, "app-artifacts", "owned.apk"), Original: assetPath}}
	if err = a.nativeLifecycleArtifactOrigin(ctx, &s, h); err != nil {
		t.Fatal(err)
	}
	fd, err := a.openNativeLifecycleArtifact(ctx, s, h)
	if err != nil {
		t.Fatal("authorized frozen asset outside workspace rejected", err)
	}
	fd.Close()
	s.Artifact.Original = path
	if err = a.nativeLifecycleArtifactOrigin(ctx, &s, h); err == nil {
		t.Fatal("run adopted caller path instead of frozen definition asset")
	}
	s.Artifact.Original = assetPath
	definition.DefinitionHash = "another-definition"
	if err = a.Store.Put(ctx, "definition", "definition", "w", definition); err != nil {
		t.Fatal(err)
	}
	if err = a.nativeLifecycleArtifactOrigin(ctx, &s, h); err == nil {
		t.Fatal("mismatched definition hash was adopted from its row key")
	}
	definition.DefinitionHash = "definition"
	if err = a.Store.Put(ctx, "definition", "definition", "w", definition); err != nil {
		t.Fatal(err)
	}
	run.RunID = "another-owner"
	if err = a.Store.Put(ctx, "run", h.OwnerID, "w", run); err != nil {
		t.Fatal(err)
	}
	if err = a.nativeLifecycleArtifactOrigin(ctx, &s, h); err == nil {
		t.Fatal("mismatched run owner was adopted from its row key")
	}
}

func TestLifecycleSourceCreatingAndOwnedCrashCheckpoints(t *testing.T) {
	for _, state := range []string{"reserved", "creating", "owned", "permitted"} {
		t.Run(state, func(t *testing.T) {
			a, p, h, path := setupLifecycle(t)
			i, err := lifecycleInput(t, a, h, path, "crash-"+state)
			if err != nil {
				t.Fatal(err)
			}
			var source nativeLifecycleSource
			if _, err = a.Store.Get(context.Background(), "native_lifecycle_source", i.InputID, &source); err != nil {
				t.Fatal(err)
			}
			source.Inspection = nil
			source.Phase = "preparing"
			source.Artifact.State = state
			if state == "reserved" {
				source.Phase = "reserved"
				i.StudioState = "planned"
				i.Settlement = "not_sent"
			}
			if state == "permitted" {
				source.Phase = "permitted"
				source.Artifact.State = "owned"
			}
			if err = a.Store.Batch(context.Background(), []store.Doc{{Kind: "input", ID: i.InputID, Workspace: "w", Value: i}, {Kind: "native_lifecycle_source", ID: i.InputID, Workspace: "w", Value: source}, {Kind: "closure", ID: lifecycleClosureID(i.InputID), Workspace: "w", Value: source.closure()}}, "test.crash", "", nil); err != nil {
				t.Fatal(err)
			}
			prepares, dispatches := p.prepares, p.dispatches
			if err = a.recoverNativeLifecycleSources(context.Background()); err != nil {
				t.Fatal(err)
			}
			if p.prepares != prepares || p.dispatches != dispatches {
				t.Fatal("recovery continued a former host's permit")
			}
			saved, err := a.nativeLifecycleSource(context.Background(), "w", i)
			if err != nil {
				t.Fatal(err)
			}
			if state == "reserved" && saved.Phase != "closed" {
				t.Fatal("pure reservation was not locally retired", saved)
			}
			if state != "reserved" && saved.Phase == "closed" {
				t.Fatal("source was inferred closed without original evidence", saved)
			}
			_ = h
		})
	}
}

func TestLifecycleSourceTerminalKnowledgeSurvivesUnclosedProducer(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	a.SetSettleTimeoutForTest(2 * time.Second)
	p.inspect = func(ctx context.Context, b providers.LifecycleSourceBinding) (providers.LifecycleSourceInspection, error) {
		r := lifecycleFixtureReceipt(b)
		return providers.LifecycleSourceInspection{Binding: b, Receipt: &r, ProducerClosed: false}, nil
	}
	i, err := lifecycleInput(t, a, h, path, "terminal-open-producer")
	if err == nil || i.Settlement != "settled_ok" {
		t.Fatal("terminal knowledge was replaced by a host timeout", i, err)
	}
	source, err := a.nativeLifecycleSource(context.Background(), "w", i)
	if err != nil || source.Phase == "closed" || source.Inspection == nil || source.Inspection.Receipt == nil || source.Inspection.ProducerClosed {
		t.Fatal(source, err)
	}
	d, _ := a.Device(context.Background(), h.DeviceID)
	if d.ActiveInputID != i.InputID || d.HoldID != h.HoldID {
		t.Fatal("terminal receipt alone released source ownership", d)
	}
	if _, err := a.Input(context.Background(), "w", h.HoldID, "", "while-source-open", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); err == nil {
		t.Fatal("unfinished tool cleanup admitted another native input")
	}
	if err := a.Release(context.Background(), "w", h.HoldID); err == nil {
		t.Fatal("unfinished tool cleanup released its owner")
	}
}

func TestLifecycleSourceClosureContractAndStopInventory(t *testing.T) {
	a, _, h, path := setupLifecycle(t)
	initial := nativeLifecycleSource{Spec: providers.LifecycleSourceSpec{SourceID: "contract-source", OwnerID: h.OwnerID, Device: contracts.Device{DeviceID: h.DeviceID}, Command: contracts.NativeCommand{RequestID: "contract-input"}}, OwnerScope: h.OwnerKind, Phase: "reserved"}
	if err := contracts.Validate("ResourceClosure", initial.closure()); err != nil {
		t.Fatal("invalid initial critical closure", err, initial.closure())
	}
	if initial.closure().Status != "pending" {
		t.Fatal(initial.closure())
	}
	i, err := lifecycleInput(t, a, h, path, "contract-completed")
	if err != nil {
		t.Fatal(err)
	}
	source, err := a.nativeLifecycleSource(context.Background(), "w", i)
	if err != nil {
		t.Fatal(err)
	}
	if err = contracts.Validate("ResourceClosure", source.closure()); err != nil {
		t.Fatal("invalid completed critical closure", err, source.closure())
	}
	clear, err := a.ClosuresClearDevice(context.Background(), h.OwnerID, h.DeviceID)
	if err != nil || !clear {
		t.Fatal("owner resource inventory rejected actual closed source", clear, err)
	}
	resources, err := a.Store.LiveRuntimeResources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, resource := range resources {
		if resource.ID == lifecycleClosureID(i.InputID) {
			t.Fatal("closed source still active", resource)
		}
	}
}

func TestLifecycleSourceEvidenceCheckpointPrecedesMaterialRetirement(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	p.evidence = map[string][]byte{"job": []byte("original immutable job"), "phase0.stdout": []byte("install bundle successfully.\n"), "phase0.stderr": {}, "done": []byte("original terminal birth and receipt")}
	i, err := lifecycleInput(t, a, h, path, "durable-raw-source")
	if err != nil || i.Settlement != "settled_ok" {
		t.Fatal(i, err)
	}
	saved, err := a.nativeLifecycleSource(context.Background(), "w", i)
	if err != nil || saved.Inspection == nil || !reflect.DeepEqual(saved.Inspection.Evidence, p.evidence) {
		t.Fatal("raw source was not preserved with original owner", saved, err)
	}
	copy := copyLifecycleInspection(*saved.Inspection)
	copy.Evidence["job"][0] = 'X'
	if saved.Inspection.Evidence["job"][0] == 'X' {
		t.Fatal("inspection raw byte ownership was shared")
	}
}

func TestLifecycleSourceRetirementRequiresDurableOriginalEvidence(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	p.evidence = map[string][]byte{"phase0.stdout": []byte("install bundle successfully.\n")}
	if _, err := a.Store.DB.Exec(`CREATE TRIGGER fail_lifecycle_observation BEFORE INSERT ON events WHEN NEW.kind='input.lifecycle_observed' BEGIN SELECT RAISE(ABORT,'injected original evidence checkpoint failure'); END;`); err != nil {
		t.Fatal(err)
	}
	i, err := lifecycleInput(t, a, h, path, "failed-raw-checkpoint")
	if err == nil || !lifecycleOutcomeUnresolved(i) || p.retires != 0 {
		t.Fatal("material cleanup ran before durable original evidence", i, err, p.retires)
	}
}

func TestLifecycleSourceRecoveryReadsOnlyIndexedPendingOwners(t *testing.T) {
	a, _, h, path := setupLifecycle(t)
	i, err := lifecycleInput(t, a, h, path, "indexed-source")
	if err != nil {
		t.Fatal(err)
	}
	// An unrelated closed historical source is deliberately not a decodable
	// lifecycle record. Indexed current-owner recovery must never load it.
	if err = a.Store.Batch(context.Background(), []store.Doc{{Kind: "native_lifecycle_source", ID: "old-source", Workspace: "w", Value: map[string]any{"spec": "historical payload need not be decoded"}}, {Kind: "closure", ID: "old-closure", Workspace: "w", Value: contracts.ResourceClosure{ResourceID: "old-closure", Kind: "native_lifecycle_source", OwnerScope: "manual", OwnerID: "old-owner", DeviceID: h.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: "original-old-closure"}}}, "test.history", "", nil); err != nil {
		t.Fatal(err)
	}
	sources, err := a.lifecycleSources(context.Background(), "w", h.DeviceID)
	if err != nil || len(sources) != 0 {
		t.Fatal("closed history was visited", sources, err)
	}
	if err = a.recoverNativeLifecycleSources(context.Background()); err != nil {
		t.Fatal("startup decoded closed unrelated source history", err)
	}
	if got, err := a.nativeLifecycleSource(context.Background(), "w", i); err != nil || got.Phase != "closed" {
		t.Fatal(got, err)
	}
}

func TestLifecycleSourceEvidenceBudgetIsLossless(t *testing.T) {
	if err := validateLifecycleEvidence(map[string][]byte{"phase0.stdout": make([]byte, (1<<20)+1)}); err == nil {
		t.Fatal("oversized original source record accepted")
	}
	if err := validateLifecycleEvidence(map[string][]byte{"one": make([]byte, 1<<20), "two": make([]byte, 1<<20), "three": []byte{1}}); err == nil {
		t.Fatal("aggregate source budget accepted")
	}
	if err := validateLifecycleEvidence(map[string][]byte{"stdout": {}, "stderr": []byte{0, 1, 255}}); err != nil {
		t.Fatal("lossless binary evidence rejected", err)
	}
}

func TestLateToolMaterialClosureCannotReopenExplicitStop(t *testing.T) {
	a, p, h, path := setupLifecycle(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	p.retire = func(context.Context, providers.LifecycleSourceBinding) error {
		close(entered)
		<-release
		return nil
	}
	done := make(chan error, 1)
	go func() { _, err := lifecycleInput(t, a, h, path, "late-tool-close"); done <- err }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("tool material cleanup did not start")
	}
	lane := a.lane(h.DeviceID)
	lane.Lock()
	d, err := a.Device(context.Background(), h.DeviceID)
	if err == nil {
		_, err = a.beginStopLocked(context.Background(), "w", d)
	}
	lane.Unlock()
	once.Do(func() { close(release) })
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	current := capturedDevice(t, a, context.Background(), h.DeviceID)
	if !current.Fenced || current.ActiveInputID != "" {
		t.Fatal("late material closure reopened Stop", current)
	}
	if _, err := a.Input(context.Background(), "w", h.HoldID, "", "after-stop", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); err == nil {
		t.Fatal("input admitted after explicit Stop")
	}
}
