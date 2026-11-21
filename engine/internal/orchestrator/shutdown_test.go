package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"dev.vilox/engine/internal/testsupport/worker"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func shutdownFixture(t *testing.T) (*Orchestrator, *testdevice.Provider, string, string, string) {
	return shutdownProviderFixture(t, nil)
}

func shutdownProviderFixture(t *testing.T, wrap func(*testdevice.Provider) providers.Provider) (*Orchestrator, *testdevice.Provider, string, string, string) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ev, err := evidence.New(db)
	if err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	var provider providers.Provider = p
	if wrap != nil {
		provider = wrap(p)
	}
	a := authority.New(db, ev, []providers.Provider{provider})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	net := netplane.New(db, ev)
	t.Cleanup(func() { net.Close() })
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	started, stopped := filepath.Join(dir, "worker-started"), filepath.Join(dir, "worker-stopped")
	script := fmt.Sprintf(`import fs from 'node:fs';process.on('SIGTERM',()=>{fs.writeFileSync(%q,'stopped');process.exit(0)});fs.writeFileSync(%q,String(process.pid));setInterval(()=>{},1000);`, stopped, started)
	bootstrap := testworker.Write(t, "export const isolatedShutdown=true;\n", script)
	sup := &workersup.Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
	t.Cleanup(func() {
		if err := sup.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	test := workersup.ManifestTest{TestID: "shutdown", Title: "shutdown", Hash: "isolated-shutdown"}
	test.Options.Requires = map[string]json.RawMessage{"visible": json.RawMessage(`"ui"`)}
	test.Options.TimeoutMs = 20000
	config := map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}}}
	snapshot := workersup.Snapshot{Version: "1.0.0", ProtocolVersion: contracts.ProtocolVersion, BundleHash: workersup.Hash(nil), Manifest: []workersup.ManifestTest{test}, Config: config}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	valueHash, hashErr := workersup.SnapshotHash(raw)
	if hashErr != nil {
		t.Fatal(hashErr)
	}
	snapshot.Hash = valueHash
	raw, err = json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "snapshot.json")
	if err = os.WriteFile(path, raw, 0400); err != nil {
		t.Fatal(err)
	}
	def := workersup.Definition{WorkspaceID: "w", SnapshotPath: path, SnapshotHash: workersup.Hash(raw), Manifest: snapshot.Manifest, Config: config}
	def.DefinitionHash = workersup.DefinitionIdentity("w", def.SnapshotHash, nil)
	w := contracts.Workspace{WorkspaceID: "w", Root: dir, Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}
	if err = db.Batch(ctx, []store.Doc{{Kind: "workspace", ID: "w", Workspace: "w", Value: w}, {Kind: "definition", ID: def.DefinitionHash, Workspace: "w", Value: def}, {Kind: "case_version", ID: "case:1", Workspace: "w", Value: contracts.CaseVersion{WorkspaceID: "w", CaseID: "case", Version: 1, DefinitionHash: def.DefinitionHash}}}, "fixture", "shutdown", nil); err != nil {
		t.Fatal(err)
	}
	devices, err := a.List(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, device := range devices {
		if _, err := a.Prepare(ctx, device.DeviceID, providers.Preparation{WorkspaceID: "w"}); err != nil {
			t.Fatal(err)
		}
	}
	o := New(db, a, authz.New(db), ev, net, sup)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = o.Close(ctx)
	})
	return o, p, def.DefinitionHash, started, stopped
}

func shutdownFile(t *testing.T, path string) []byte {
	t.Helper()
	deadline := time.After(5 * time.Second)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
			return raw
		}
		select {
		case <-deadline:
			t.Fatal("managed worker did not reach expected lifecycle", filepath.Base(path))
		case <-ticker.C:
		}
	}
}

func shutdownAttempt(t *testing.T, o *Orchestrator, run contracts.Run) contracts.Attempt {
	t.Helper()
	current, err := o.Status(context.Background(), "w", run.RunID)
	if err != nil || len(current.AttemptIDs) != 1 {
		t.Fatal(current, err)
	}
	var attempt contracts.Attempt
	if _, err = o.Store.Get(context.Background(), "attempt", current.AttemptIDs[0], &attempt); err != nil {
		t.Fatal(err)
	}
	return attempt
}

func TestCloseCancelsRealWorkerAndWaitsForAcceptedOperations(t *testing.T) {
	o, _, definition, started, stopped := shutdownFixture(t)
	run, err := o.Start(context.Background(), "w", definition, []string{"fake-device"}, "regression", StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(shutdownFile(t, started)))
	if err != nil {
		t.Fatal(err)
	}
	attempt := shutdownAttempt(t, o, run)
	release, err := o.enterAttemptOp(attempt.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	leave := func() { once.Do(release) }
	defer leave()
	closed := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { closed <- o.Close(ctx) }()
	shutdownFile(t, stopped)
	deadline := time.Now().Add(time.Second)
	for {
		err = syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatal("author process still exists after cancellation", pid, err)
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case err := <-closed:
		t.Fatal("close returned while an accepted handler still owns its source", err)
	default:
	}
	leave()
	if err = <-closed; err != nil {
		t.Fatal(err)
	}
	run, err = o.Status(context.Background(), "w", run.RunID)
	if err != nil || run.SealedAt == "" || run.Verdict.ExitCode == 0 {
		t.Fatal("cancelled run was not honestly sealed", run, err)
	}
	if _, err = o.Start(context.Background(), "w", definition, []string{"fake-device"}, "regression", StartOptions{}); !errors.Is(err, ErrStopping) {
		t.Fatal("shutdown reopened admission", err)
	}
}

func TestCloseTimeoutPreservesUnknownInputAndLiveSource(t *testing.T) {
	o, provider, definition, started, stopped := shutdownFixture(t)
	run, err := o.Start(context.Background(), "w", definition, []string{"fake-device"}, "regression", StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	shutdownFile(t, started)
	attempt := shutdownAttempt(t, o, run)
	release, err := o.enterAttemptOp(attempt.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	leave := func() { once.Do(release) }
	defer leave()
	if err = provider.SetInputFault("shutdown-unknown", "disconnect"); err != nil {
		t.Fatal(err)
	}
	observation, err := o.Authority.Observe(context.Background(), "w", attempt.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	input, err := o.Authority.Input(context.Background(), "w", attempt.HoldID, attempt.AttemptID, "shutdown-unknown", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, observation.ObsID)
	if err == nil || input.Settlement != "interrupted" {
		t.Fatal("fixture failed to produce genuine unresolved input", input, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err = o.Close(ctx)
	if !errors.Is(err, ErrShutdownUnresolved) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("bounded shutdown claimed completion", err)
	}
	shutdownFile(t, stopped)
	var retained contracts.NativeInput
	if _, err = o.Store.Get(context.Background(), "input", input.InputID, &retained); err != nil || retained.Settlement != input.Settlement {
		t.Fatal("shutdown rewrote unknown effect", retained, err)
	}
	o.runMu.Lock()
	active := len(o.active)
	o.runMu.Unlock()
	if active != 1 {
		t.Fatal("timeout discarded live run owner", active)
	}
	if attempt = shutdownAttempt(t, o, run); attempt.SealedAt != "" {
		t.Fatal("blocked source was prematurely sealed", attempt)
	}
	leave()
	select {
	case <-o.drained:
	case <-time.After(5 * time.Second):
		t.Fatal("released source did not eventually drain")
	}
	if _, err = o.Store.Get(context.Background(), "input", input.InputID, &retained); err != nil || retained.Settlement != input.Settlement {
		t.Fatal(retained, err)
	}
}

func TestCloseCancelsExplorationModelAndSealsRun(t *testing.T) {
	var provider *completionProvider
	o, _, _, _, _ := shutdownProviderFixture(t, func(p *testdevice.Provider) providers.Provider {
		provider = &completionProvider{Provider: p}
		return provider
	})
	entered, retired := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		r.Body.Close()
		close(entered)
		<-r.Context().Done()
		close(retired)
	}))
	defer server.Close()
	gateway := model.New(o.Store, o.Evidence)
	config := model.Config{WorkspaceID: "w", ConnectionID: "primary", Protocol: "openai-decisions", Provider: "local", Endpoint: server.URL, Model: "shutdown-fixture"}
	if _, err := configureModelConnection(context.Background(), gateway, "w", config, "decide"); err != nil {
		t.Fatal(err)
	}
	o.SetModel(gateway)
	preparation, err := o.PrepareExploration(context.Background(), "w", []string{"fake-device"}, contracts.ExplorationSpec{Goal: "wait for managed cancellation"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := o.Explore(context.Background(), "w", preparation.DefinitionHash, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("exploration never reached inference")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	barrier := newCompletionBarrier(t)
	provider.stop.Store(barrier)
	device, err := o.Authority.Device(ctx, "fake-device")
	if err != nil {
		t.Fatal(err)
	}
	hold, err := o.Authority.Hold(ctx, device.HoldID, "w")
	if err != nil {
		t.Fatal(err)
	}
	// Hold a real original-owner stop in native I/O before canceling the model.
	// Close's own cancel and the execution's final release must both wait for it.
	stopped := make(chan error, 1)
	go func() { stopped <- o.stopOwnedRunHold(ctx, "w", hold) }()
	completionSignal(t, barrier.entered)
	closed := make(chan error, 1)
	go func() { closed <- o.Close(ctx) }()
	completionUsers(t, o, run, "fake-device", 3)
	current, err := o.Status(context.Background(), "w", run.RunID)
	if err != nil || current.SealedAt != "" {
		t.Fatal("exploration sealed before its cancel fence completed", current, err)
	}
	barrier.open()
	if err = <-stopped; err != nil {
		t.Fatal(err)
	}
	if err = <-closed; err != nil {
		t.Fatal(err)
	}
	select {
	case <-retired:
	case <-time.After(time.Second):
		t.Fatal("inference transport outlived managed close")
	}
	run, err = o.Status(context.Background(), "w", run.RunID)
	if err != nil || run.SealedAt == "" || run.Verdict.ExitCode == 0 {
		t.Fatal(run, err)
	}
	if _, err = o.Explore(context.Background(), "w", "unread", nil); !errors.Is(err, ErrStopping) {
		t.Fatal(err)
	}
	completionGatesEmpty(t, o)
}

func TestStopAdmissionAtomicallyExcludesNewRuns(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	o := &Orchestrator{Store: db}
	var group sync.WaitGroup
	for index := 0; index < 100; index++ {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			_, ctx, done, err := o.admitRun(context.Background(), "w", fmt.Sprint(index))
			if errors.Is(err, ErrStopping) {
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
			defer done()
			<-ctx.Done()
		}(index)
	}
	o.StopAdmission()
	group.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := o.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Start(ctx, "w", "unread", []string{"unread"}, "draft", StartOptions{}); !errors.Is(err, ErrStopping) {
		t.Fatal(err)
	}
	if _, err := o.Explore(ctx, "w", "unread", nil); !errors.Is(err, ErrStopping) {
		t.Fatal(err)
	}
}

func TestCloseCancelsInFlightAdmissionWithoutQueuedSideEffects(t *testing.T) {
	o, _, _, _, _ := shutdownFixture(t)
	admission, _, finish, err := o.admitRun(context.Background(), "w", "pending-admission")
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	retired := make(chan struct{})
	go func() { <-admission.Done(); finish(); close(retired) }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := o.Close(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-retired:
	case <-ctx.Done():
		t.Fatal("admission context outlived close")
	}
	assertNoVerificationRunDispatch(t, o)
}

func TestCloseRejectsUnsealedReceiptEvenAfterExecutionSourceRetired(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	o := &Orchestrator{Store: db}
	_, _, finish, err := o.admitRun(context.Background(), "w", "unsealed")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Put(context.Background(), "run", "unsealed", "w", contracts.Run{RunID: "unsealed", WorkspaceID: "w", Lifecycle: "host_interrupted"}); err != nil {
		t.Fatal(err)
	}
	o.StopAdmission()
	finish()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err = o.Close(ctx); !errors.Is(err, ErrShutdownUnresolved) || !strings.Contains(err.Error(), "RUN_SHUTDOWN_UNSEALED") {
		t.Fatal("unsealed run became successful shutdown", err)
	}
}

func TestCloseDistinguishesSealedCriticalProducerFromUncertainRemoteResult(t *testing.T) {
	for _, critical := range []bool{false, true} {
		t.Run(fmt.Sprint("critical=", critical), func(t *testing.T) {
			db, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			o := &Orchestrator{Store: db}
			_, _, finish, err := o.admitRun(context.Background(), "w", "sealed")
			if err != nil {
				t.Fatal(err)
			}
			run := contracts.Run{RunID: "sealed", WorkspaceID: "w", Lifecycle: "finished", SealedAt: store.Now(),
				Cleanup: []contracts.ResourceClosure{{ResourceID: "unresolved", Critical: critical, RequiredForVerdict: true, Status: "unresolved"}}}
			if err = db.Put(context.Background(), "run", run.RunID, "w", run); err != nil {
				t.Fatal(err)
			}
			o.StopAdmission()
			finish()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			err = o.Close(ctx)
			if critical && !errors.Is(err, ErrShutdownUnresolved) || !critical && err != nil {
				t.Fatal("sealed verdict was confused with producer closure", critical, err)
			}
			var retained contracts.Run
			if _, err = db.Get(context.Background(), "run", run.RunID, &retained); err != nil || retained.Cleanup[0].Status != "unresolved" {
				t.Fatal("shutdown rewrote the unresolved receipt", retained, err)
			}
		})
	}
}

func TestCloseCallerTimeoutAllowsConcurrentWaitersToObserveCompletion(t *testing.T) {
	o, _, definition, started, stopped := shutdownFixture(t)
	run, err := o.Start(context.Background(), "w", definition, []string{"fake-device"}, "regression", StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	shutdownFile(t, started)
	attempt := shutdownAttempt(t, o, run)
	release, err := o.enterAttemptOp(attempt.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	leave := func() { once.Do(release) }
	defer leave()
	first, cancelFirst := context.WithTimeout(context.Background(), 20*time.Millisecond)
	err = o.Close(first)
	cancelFirst()
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrShutdownUnresolved) {
		t.Fatal("first wait did not time out while an accepted handler remained", err)
	}
	shutdownFile(t, stopped)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results := make(chan error, 8)
	for range cap(results) {
		go func() { results <- o.Close(ctx) }()
	}
	leave()
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal("later waiter inherited the first caller's timeout", err)
		}
	}
	current, err := o.Status(ctx, "w", run.RunID)
	if err != nil || current.SealedAt == "" || !current.CancelRequested {
		t.Fatal("shutdown did not observe actual cancellation and sealing", current, err)
	}
	var cancellations int
	if err := o.Store.DB.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE kind='run.cancel' AND subject=?", run.RunID).Scan(&cancellations); err != nil || cancellations != 1 {
		t.Fatal("concurrent close replayed cancellation", cancellations, err)
	}
}

func TestCloseRetryUsesExactCurrentResourceWithoutRewritingHistory(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	o := &Orchestrator{Store: db}
	_, _, finish, err := o.admitRun(ctx, "w", "recoverable")
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	resource := contracts.ResourceClosure{ResourceID: "owned-source", Kind: "device_execution", OwnerScope: "run", OwnerID: "recoverable", DeviceID: "device", Critical: true, Status: "unresolved"}
	run := contracts.Run{RunID: "recoverable", WorkspaceID: "w", Lifecycle: "finished", SealedAt: store.Now(), Cleanup: []contracts.ResourceClosure{resource}}
	if err := db.Batch(ctx, []store.Doc{{Kind: "run", ID: run.RunID, Workspace: "w", Value: run}, {Kind: "closure", ID: resource.ResourceID, Workspace: "w", Value: resource}}, "fixture", run.RunID, nil); err != nil {
		t.Fatal(err)
	}
	o.StopAdmission()
	finish()
	if err := o.Close(ctx); !errors.Is(err, ErrShutdownUnresolved) {
		t.Fatal("unresolved producer was accepted", err)
	}
	resource.Status, resource.ProofRef, resource.DeviceID = "closed", "terminal-proof", "different-device"
	if err := db.Put(ctx, "closure", resource.ResourceID, "w", resource); err != nil {
		t.Fatal(err)
	}
	if err := o.Close(ctx); !errors.Is(err, ErrShutdownUnresolved) {
		t.Fatal("a different device's closure retired the historical owner", err)
	}
	resource.DeviceID = "device"
	if err := db.Put(ctx, "closure", resource.ResourceID, "w", resource); err != nil {
		t.Fatal(err)
	}
	if err := o.Close(ctx); err != nil {
		t.Fatal("current exact-owner closure remained hidden by the first failure", err)
	}
	var retained contracts.Run
	if _, err := db.Get(ctx, "run", run.RunID, &retained); err != nil || retained.Cleanup[0].Status != "unresolved" {
		t.Fatal("successful later shutdown rewrote historical uncertainty", retained, err)
	}
	var cancellations int
	if err := db.DB.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE kind='run.cancel' AND subject=?", run.RunID).Scan(&cancellations); err != nil || cancellations != 1 {
		t.Fatal("resource reconciliation replayed cancellation", cancellations, err)
	}
}

func TestCloseWaitCancellationDoesNotCancelOwnedTransition(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	o := &Orchestrator{Store: db}
	_, _, finish, err := o.admitRun(ctx, "w", "waiting-transition")
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	run := contracts.Run{RunID: "waiting-transition", WorkspaceID: "w", Lifecycle: "queued"}
	if err := db.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	// Keep the real lifecycle transition behind another state writer until the
	// first observer has timed out. The owner must still persist cancellation.
	o.mu.Lock()
	locked := true
	defer func() {
		if locked {
			o.mu.Unlock()
		}
	}()
	first, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	err = o.Close(first)
	cancel()
	o.mu.Unlock()
	locked = false
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	select {
	case <-o.shutdownDone:
	case <-time.After(3 * time.Second):
		t.Fatal("owned cancellation did not resume after the first caller left")
	}
	if run, err = o.Status(ctx, "w", run.RunID); err != nil || !run.CancelRequested || run.Lifecycle != "stopping" {
		t.Fatal("caller timeout cancelled the actual owner transition", run, err)
	}
	run.SealedAt, run.Lifecycle = store.Now(), "finished"
	if err := db.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	finish()
	if err := o.Close(ctx); err != nil {
		t.Fatal("later observer did not see actual completion", err)
	}
}
