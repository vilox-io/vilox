package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
)

// These fixtures exercise the authenticated RPC and durable authority paths;
// they do not count as native device acceptance.
type reconcileDiagnosticProvider struct {
	*testdevice.Provider
	failedStage                    string
	cause                          error
	reattaches                     atomic.Int32
	queries                        atomic.Int32
	fences                         atomic.Int32
	inputs                         atomic.Int32
	attachEntered, attachRelease   chan struct{}
	journalEntered, journalRelease chan struct{}
}

func (p *reconcileDiagnosticProvider) Reattach(ctx context.Context, d contracts.Device, _ contracts.PreparationRecord) (contracts.Device, error) {
	if p.reattaches.Add(1) == 1 && p.attachEntered != nil {
		close(p.attachEntered)
		select {
		case <-p.attachRelease:
		case <-ctx.Done():
			return d, ctx.Err()
		}
	}
	if p.failedStage == "reattach" {
		return d, p.cause
	}
	return d, nil
}

func (p *reconcileDiagnosticProvider) Fence(ctx context.Context, d contracts.Device, epoch string) (contracts.JournalProof, error) {
	p.fences.Add(1)
	if p.failedStage == "stop" {
		return contracts.JournalProof{}, p.cause
	}
	return p.Provider.Fence(ctx, d, epoch)
}

func (p *reconcileDiagnosticProvider) Journal(ctx context.Context, d contracts.Device) (contracts.JournalProof, error) {
	query := p.queries.Add(1)
	if query == 1 && p.journalEntered != nil {
		close(p.journalEntered)
		select {
		case <-p.journalRelease:
		case <-ctx.Done():
			return contracts.JournalProof{}, ctx.Err()
		}
	}
	// Stop independently reads the journal before issuing its fence. Fail only
	// the final reconciliation read so these two public boundaries are distinct.
	if p.failedStage == "journal" && query == 2 {
		return contracts.JournalProof{}, p.cause
	}
	return p.Provider.Journal(ctx, d)
}

func (p *reconcileDiagnosticProvider) Input(ctx context.Context, d contracts.Device, command contracts.NativeCommand) (contracts.Receipt, error) {
	p.inputs.Add(1)
	return p.Provider.Input(ctx, d, command)
}

func TestReconcileRPCReportsFailedBoundaryWithoutPrivateCause(t *testing.T) {
	for _, stage := range []string{"reattach", "stop", "journal", ""} {
		t.Run(stage, func(t *testing.T) {
			s, token, provider, d := reconcileRPCFixture(t)
			provider.failedStage = stage
			provider.cause = errors.New("Post http://private-route/path: token=private-material failed")
			ctx := context.Background()
			requestID := fmt.Sprintf("%d:%s", time.Now().UnixMilli(), strings.Repeat("x", 20))
			status, response := request(t, s, token, "input.reconcile", "w", requestID, map[string]any{"deviceId": d.DeviceID})
			want := ""
			if stage != "" {
				want = "INPUT_RECONCILE_" + strings.ToUpper(stage) + "_FAILED"
			}
			if status != 200 || response.Error.Code != want {
				t.Fatalf("status=%d error=%+v want=%s", status, response.Error, want)
			}
			if strings.Contains(response.Error.Message, "private") || response.Error.Data != nil || provider.inputs.Load() != 0 {
				t.Fatal("reconciliation disclosed its cause or dispatched a new input", response.Error, provider.inputs.Load())
			}
			if stage == "" {
				device, err := s.Authority.Device(ctx, d.DeviceID)
				if err != nil || device.Fenced {
					t.Fatal("successful reconciliation stayed fenced", device, err)
				}
			}
		})
	}
}

func TestReconcileStageRetainsCauseButOverridesPublicCauseClassification(t *testing.T) {
	s, _ := testAPI(t)
	for _, cause := range []error{store.ErrNotFound, store.ErrConflict, &authority.Error{Code: "INPUT_UNCERTAIN", InputID: "private-input-id", Settlement: "unknown_in_flight"}} {
		for _, stage := range []reconcileStage{reconcileReattach, reconcileStop, reconcileJournal} {
			wrapped := &reconcileError{stage: stage, cause: cause}
			if !errors.Is(wrapped, cause) {
				t.Fatal("internal cause was discarded")
			}
			response := s.response(nil, wrapped)
			if response.Error.Code != wrapped.Error() || response.Error.Data != nil {
				t.Fatalf("cause classification escaped stage boundary: %+v; want=%s", response.Error, wrapped.Error())
			}
		}
	}
}

func TestRunReconcileRPCReportsActualStageAndRetainsNativeIdentity(t *testing.T) {
	for _, stage := range []string{"reattach", "stop", "journal", ""} {
		t.Run(stage, func(t *testing.T) {
			s, token, provider, d := reconcileRPCFixture(t)
			ctx := context.Background()
			run := contracts.Run{RunID: "original-run", WorkspaceID: "w", DeviceIDs: []string{d.DeviceID}, Lifecycle: "running"}
			if err := s.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
				t.Fatal(err)
			}
			hold, err := s.Authority.Acquire(ctx, "w", d.DeviceID, run.RunID, "run")
			if err != nil {
				t.Fatal(err)
			}
			// No execution was started in this fixture; its actual producer
			// boundary is explicitly retired before requesting recovery.
			resource := lifecycle.DeviceExecutionResource(hold)
			resource.Status, resource.ProofRef = "closed", "test-producer-never-started"
			if err = s.Store.Put(ctx, "closure", resource.ResourceID, "w", resource); err != nil {
				t.Fatal(err)
			}
			provider.failedStage = stage
			provider.cause = errors.New("native route contains private-token-material")
			status, response := recoveryRPCResponse(t, startRecoveryRPC(t, s, token, "input.reconcile", d.DeviceID))
			want := ""
			if stage != "" {
				want = "INPUT_RECONCILE_" + strings.ToUpper(stage) + "_FAILED"
			}
			if status != 200 || response.Error.Code != want || response.Error.Data != nil || strings.Contains(response.Error.Message, "private") || provider.inputs.Load() != 0 {
				t.Fatal("run recovery leaked its cause, replayed input, or lost its stage", status, response.Error, want)
			}
			if stage == "" {
				current, err := s.Authority.Device(ctx, d.DeviceID)
				if err != nil || current.Fenced || current.HoldID != "" || provider.reattaches.Load() != 1 || provider.fences.Load() != 1 || provider.queries.Load() != 2 {
					t.Fatal("run recovery did not release from one genuine fence", current, err)
				}
			}
		})
	}
}

func reconcileRPCFixture(t *testing.T) (*Server, string, *reconcileDiagnosticProvider, contracts.Device) {
	t.Helper()
	s, token := testAPI(t)
	base, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { base.Close() })
	provider := &reconcileDiagnosticProvider{Provider: base}
	ev, err := evidence.New(s.Store)
	if err != nil {
		t.Fatal(err)
	}
	s.Authority = authority.New(s.Store, ev, []providers.Provider{provider})
	s.Net = netplane.New(s.Store, ev)
	s.Orchestrator = orchestrator.New(s.Store, s.Authority, s.Auth, ev, s.Net, nil)
	ctx := context.Background()
	if err = s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}}); err != nil {
		t.Fatal(err)
	}
	discovery, err := base.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	d := discovery.Devices[0]
	d.PreparationID = store.ID("prepare")
	prepared := contracts.PreparationRecord{PreparationID: d.PreparationID, WorkspaceID: "w", DeviceID: d.DeviceID, Kind: "native", State: "completed", BaseDevice: d, CandidateDevice: d, BindingProof: map[string]any{"fixture": true}}
	if err = s.Store.Batch(ctx, []store.Doc{{Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "preparation", ID: prepared.PreparationID, Workspace: "w", Value: prepared}}, "test.prepared", d.DeviceID, nil); err != nil {
		t.Fatal(err)
	}
	return s, token, provider, d
}

func startRecoveryRPC(t *testing.T, s *Server, token, method, device string) <-chan *httptest.ResponseRecorder {
	t.Helper()
	requestID := fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("request"))
	body, err := json.Marshal(contracts.APIRequest{Method: method, WorkspaceID: "w", RequestID: requestID, Params: map[string]any{"deviceId": device}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	r := httptest.NewRequest("POST", "/rpc", bytes.NewReader(body)).WithContext(ctx)
	r.Header.Set("Authorization", "Bearer "+token)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response := httptest.NewRecorder()
		s.rpc(response, r)
		done <- response
	}()
	return done
}

func recoveryRPCResponse(t *testing.T, done <-chan *httptest.ResponseRecorder) (int, contracts.APIResponse) {
	t.Helper()
	select {
	case recorder := <-done:
		var response contracts.APIResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return recorder.Code, response
	case <-time.After(2 * time.Second):
		t.Fatal("recovery RPC did not return after its controlled boundary")
		return 0, contracts.APIResponse{}
	}
}

func waitRecoveryRPCBoundary(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("recovery RPC did not reach its controlled native boundary")
	}
}

func TestRecoveryRPCReattachCannotAdoptLaterHolder(t *testing.T) {
	for _, method := range []string{"device.reattach", "input.reconcile"} {
		for _, held := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/held=%t", method, held), func(t *testing.T) {
				s, token, provider, d := reconcileRPCFixture(t)
				ctx := context.Background()
				var old contracts.Hold
				if held {
					var err error
					old, err = s.Authority.Acquire(ctx, "w", d.DeviceID, "original", "manual")
					if err != nil {
						t.Fatal(err)
					}
				}
				provider.attachEntered, provider.attachRelease = make(chan struct{}), make(chan struct{})
				defer close(provider.attachRelease)
				done := startRecoveryRPC(t, s, token, method, d.DeviceID)
				waitRecoveryRPCBoundary(t, provider.attachEntered)
				if held {
					if err := s.Authority.Release(ctx, "w", old.HoldID); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := s.Authority.Acquire(ctx, "w", d.DeviceID, "later-run", "run"); err != nil {
					t.Fatal(err)
				}
				before, err := s.Authority.Device(ctx, d.DeviceID)
				if err != nil {
					t.Fatal(err)
				}
				provider.attachRelease <- struct{}{}
				status, response := recoveryRPCResponse(t, done)
				want := "NATIVE_OWNER_CHANGED"
				if method == "input.reconcile" {
					want = "INPUT_RECONCILE_REATTACH_FAILED"
				}
				if status != 200 || response.Error.Code != want {
					t.Fatal(status, response.Error, want)
				}
				after, err := s.Authority.Device(ctx, d.DeviceID)
				if err != nil || !reflect.DeepEqual(before, after) || provider.fences.Load() != 0 || provider.queries.Load() != 0 || provider.inputs.Load() != 0 {
					t.Fatal("late recovery changed, fenced, or dispatched into the new owner", after, err)
				}
			})
		}
	}
}

func TestReconcileRPCConsumesOriginalRunHoldAfterCancellation(t *testing.T) {
	s, token, provider, d := reconcileRPCFixture(t)
	ctx := context.Background()
	run := contracts.Run{RunID: "original-run", WorkspaceID: "w", DeviceIDs: []string{d.DeviceID}, Lifecycle: "running"}
	if err := s.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	hold, err := s.Authority.Acquire(ctx, "w", d.DeviceID, run.RunID, "run")
	if err != nil {
		t.Fatal(err)
	}
	status, response := recoveryRPCResponse(t, startRecoveryRPC(t, s, token, "input.reconcile", d.DeviceID))
	// Cancellation notifies the source before native recovery. The finalizer
	// may fence it again while its execution resource remains open; neither
	// that cleanup attempt nor a terminal journal can release this producer.
	if status != 200 || response.Error.Code != "INPUT_RECONCILE_JOURNAL_FAILED" || provider.reattaches.Load() != 1 || provider.fences.Load() < 1 || provider.queries.Load() < 2 || provider.inputs.Load() != 0 {
		t.Fatal("same original run holder did not pass through explicit recovery stages", status, response.Error)
	}
	current, err := s.Authority.Device(ctx, d.DeviceID)
	if err != nil || current.HoldID != hold.HoldID || !current.Fenced || current.Epoch == d.Epoch {
		t.Fatal("recovery discarded its active original producer or epoch", current, err)
	}
	var cancelled contracts.Run
	if _, err := s.Store.Get(ctx, "run", run.RunID, &cancelled); err != nil || !reflect.DeepEqual(cancelled.CancelledDeviceIDs, []string{d.DeviceID}) {
		t.Fatal("run cancellation was not recorded", cancelled, err)
	}
}

func TestReconcileRPCCancellationCannotAdoptReplacementRunHold(t *testing.T) {
	s, token, provider, d := reconcileRPCFixture(t)
	ctx := context.Background()
	run := contracts.Run{RunID: "original-run", WorkspaceID: "w", DeviceIDs: []string{d.DeviceID}, Lifecycle: "running"}
	if err := s.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
		t.Fatal(err)
	}
	hold, err := s.Authority.Acquire(ctx, "w", d.DeviceID, run.RunID, "run")
	if err != nil {
		t.Fatal(err)
	}
	// This fixture has not started a managed device execution loop. Its source
	// is already retired before the request; independent recovery can release H1.
	resource := lifecycle.DeviceExecutionResource(hold)
	resource.Status, resource.ProofRef = "closed", "test-producer-never-started"
	if err = s.Store.Put(ctx, "closure", resource.ResourceID, "w", resource); err != nil {
		t.Fatal(err)
	}
	provider.journalEntered, provider.journalRelease = make(chan struct{}), make(chan struct{})
	defer close(provider.journalRelease)
	done := startRecoveryRPC(t, s, token, "input.reconcile", d.DeviceID)
	waitRecoveryRPCBoundary(t, provider.journalEntered)
	current, err := s.Authority.Device(ctx, d.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := s.Authority.Stop(ctx, "w", current)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Authority.Reconcile(ctx, "w", stopped); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Authority.Acquire(ctx, "w", d.DeviceID, "later-run", "run"); err != nil {
		t.Fatal(err)
	}
	before, err := s.Authority.Device(ctx, d.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	provider.journalRelease <- struct{}{}
	status, response := recoveryRPCResponse(t, done)
	if status != 200 || response.Error.Code != "INPUT_RECONCILE_STOP_FAILED" {
		t.Fatal("old recovery stop adopted the replacement holder", status, response.Error)
	}
	after, err := s.Authority.Device(ctx, d.DeviceID)
	if err != nil || !reflect.DeepEqual(before, after) || provider.reattaches.Load() != 1 || provider.fences.Load() != 1 || provider.queries.Load() != 3 || provider.inputs.Load() != 0 {
		t.Fatal("old cancellation continuation affected its replacement", after, err)
	}
}

func TestReconcileRPCNormalUnheldAndManualHeldRecovery(t *testing.T) {
	for _, held := range []bool{false, true} {
		t.Run(fmt.Sprintf("held=%t", held), func(t *testing.T) {
			s, token, provider, d := reconcileRPCFixture(t)
			ctx := context.Background()
			if held {
				if _, err := s.Authority.Acquire(ctx, "w", d.DeviceID, "original", "manual"); err != nil {
					t.Fatal(err)
				}
			}
			status, response := recoveryRPCResponse(t, startRecoveryRPC(t, s, token, "input.reconcile", d.DeviceID))
			if status != 200 || response.Error.Code != "" {
				t.Fatal(status, response.Error)
			}
			current, err := s.Authority.Device(ctx, d.DeviceID)
			if err != nil || current.Fenced || current.HoldID != "" || provider.reattaches.Load() != 1 || provider.fences.Load() != 1 || provider.queries.Load() != 2 || provider.inputs.Load() != 0 {
				t.Fatal("normal explicit recovery did not release only its original owner", current, err)
			}
		})
	}
}

func TestReconcileRPCPreservesUnknownInputWithoutReplay(t *testing.T) {
	for _, kind := range []string{"manual", "run"} {
		t.Run(kind, func(t *testing.T) { reconcileRPCPreservesUnknownInputWithoutReplay(t, kind) })
	}
}

func reconcileRPCPreservesUnknownInputWithoutReplay(t *testing.T, kind string) {
	s, token, provider, d := reconcileRPCFixture(t)
	ctx := context.Background()
	if err := s.Authority.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	if kind == "run" {
		run := contracts.Run{RunID: "original", WorkspaceID: "w", DefinitionHash: "unknown-recovery-definition", DeviceIDs: []string{d.DeviceID}, Lifecycle: "running"}
		if err := s.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
			t.Fatal(err)
		}
		definition := map[string]any{"workspaceId": "w", "config": map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]string{"android": "dev.vilox.fixture"}}}}
		if err := s.Store.Put(ctx, "definition", run.DefinitionHash, "w", definition); err != nil {
			t.Fatal(err)
		}
	}
	hold, err := s.Authority.Acquire(ctx, "w", d.DeviceID, "original", kind)
	if err != nil {
		t.Fatal(err)
	}
	if err = provider.SetInputFault("uncertain-recovery", "disconnect"); err != nil {
		t.Fatal(err)
	}
	input, err := s.Authority.Input(ctx, "w", hold.HoldID, "", "uncertain-recovery", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	if err == nil || input.Settlement != "unknown_maybe_dispatched" && input.Settlement != "unknown_in_flight" {
		t.Fatal("controlled native uncertainty was not reached", input, err)
	}
	before, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	status, response := recoveryRPCResponse(t, startRecoveryRPC(t, s, token, "input.reconcile", d.DeviceID))
	if status != 200 || response.Error.Code != "INPUT_RECONCILE_JOURNAL_FAILED" || provider.inputs.Load() != 1 {
		t.Fatal("recovery replayed or manufactured settlement for unknown input", status, response.Error, provider.inputs.Load())
	}
	var persisted contracts.NativeInput
	if _, err = s.Store.Get(ctx, "input", input.InputID, &persisted); err != nil {
		t.Fatal(err)
	}
	after, err := json.Marshal(persisted)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("recovery rewrote the historical unknown input", persisted, err)
	}
	current, err := s.Authority.Device(ctx, d.DeviceID)
	if err != nil || !current.Fenced || current.HoldID != hold.HoldID || current.ActiveInputID != input.InputID {
		t.Fatal("unknown input lost its original authority", current, err)
	}
}
