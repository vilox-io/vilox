package orchestrator

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/deviceendpoint"
	"github.com/vilox-io/vilox/engine/internal/evidence"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/protocolsource"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/webview"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

type Orchestrator struct {
	pluginProcesses  extensions.ProcessPool
	Store            *store.Store
	Authority        *authority.Authority
	Evidence         *evidence.Store
	Net              *netplane.Netplane
	Workers          *workersup.Supervisor
	Model            *model.Gateway
	Providers        map[string]providers.Provider
	Endpoints        *deviceendpoint.Manager
	Protocol         *protocolsource.Manager
	WebViews         *webview.Manager
	RuntimeVersion   string
	RuntimeBuildID   string
	StartBatchLogs   func(ctx context.Context, deviceID string, writeError func(error)) BatchLogSession
	runMu            sync.Mutex
	closing          bool
	handover         bool
	runAdmissions    map[string]int
	stepTraces       sync.Map
	appCommits       sync.Map
	fileRuns         sync.Map
	queueMu          sync.Mutex
	deviceQueues     map[string]*deviceQueue
	queueStop        chan struct{}
	queueOnce        sync.Once
	queueWG          sync.WaitGroup
	StartBatchReplay func(ctx context.Context, deviceID string, windowSeconds int) (BatchReplaySession, error)

	observationMu sync.Mutex
	observations  map[string]authority.RunObservation

	// iosSimulatorGate serializes capture acquisition across concurrent iOS
	// simulator batches; see ios_simulator_gate.go for the platform rationale.
	iosSimulatorGate iosSimulatorGate
}

// BatchLogSession is the orchestrator-owned boundary of one device batch log
// stream. FinishAttempt closes the attribution window. Close drains and
// archives the batch, returning paths for attempts with incomplete logs.
type BatchLogSession interface {
	BeginAttempt(path string) error
	FinishAttempt(path string) error
	Close() map[string]bool
}

// BatchReplaySession is the orchestrator-owned boundary of one device batch's
// experimental H.264 failure replay ring buffer. JPEG-only devices have a nil
// session and are skipped.
type BatchReplaySession interface {
	SaveFailure(since time.Time, mp4Path, metaPath string) (bool, error)
	Close()
}

// SetModel wires the single Engine model gateway after construction. Keeping
// this explicit prevents worker code from creating an out-of-band provider.
func (o *Orchestrator) SetModel(g *model.Gateway) { o.Model = g }

func New(s *store.Store, a *authority.Authority, e *evidence.Store, n *netplane.Netplane, w *workersup.Supervisor) *Orchestrator {
	o := &Orchestrator{
		Store: s, Authority: a, Evidence: e, Net: n, Workers: w,
		deviceQueues:  map[string]*deviceQueue{},
		queueStop:     make(chan struct{}),
		observations:  map[string]authority.RunObservation{},
		runAdmissions: map[string]int{},
	}
	a.SetRunObservationProvider(o.latestRunObservation)
	return o
}

func (o *Orchestrator) latestRunObservation(deviceID string) (authority.RunObservation, bool) {
	o.observationMu.Lock()
	defer o.observationMu.Unlock()
	frame, ok := o.observations[deviceID]
	return frame, ok
}

func (o *Orchestrator) putRunObservation(deviceID string, frame authority.RunObservation) {
	o.observationMu.Lock()
	o.observations[deviceID] = frame
	o.observationMu.Unlock()
}

// clearRunObservation drops the device's run evidence when the run releases
// the device. It runs before the write hold is released, so the next run's
// evidence cannot be removed by this one's cleanup.
func (o *Orchestrator) clearRunObservation(deviceID string) {
	o.observationMu.Lock()
	delete(o.observations, deviceID)
	o.observationMu.Unlock()
}

func (o *Orchestrator) Workspace(ctx context.Context, id string) (contracts.Workspace, error) {
	var w contracts.Workspace
	_, e := o.Store.Get(ctx, "workspace", id, &w)
	return w, e
}

func (o *Orchestrator) WorkspaceBusy(workspace string) bool {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	return o.runsBusyLocked(workspace)
}

// WorkspaceExclusive serializes a workspace file change against run admission
// and refuses to proceed while a run is collecting files or a live run still
// owns the workspace.
func (o *Orchestrator) WorkspaceExclusive(workspace string, mutate func() error) error {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	if o.runsBusyLocked(workspace) {
		return errors.New("WORKSPACE_BUSY")
	}
	return mutate()
}

func (o *Orchestrator) RemoveWorkspaceExclusive(workspace string, remove func() error) error {
	return o.WorkspaceExclusive(workspace, remove)
}

// workspaceAdmission reserves a workspace while a run collects and validates
// its files. File-changing operations refuse while the reservation is active;
// run registration replaces it with the registered fileRun.
type workspaceAdmission struct {
	o         *Orchestrator
	workspace string
	active    bool
}

// beginWorkspaceAdmission reads the workspace and registers its reservation
// under the same lock, so a file change cannot land between the read and the
// reservation.
func (o *Orchestrator) beginWorkspaceAdmission(ctx context.Context, workspace string) (*workspaceAdmission, contracts.Workspace, error) {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	if o.closing {
		return nil, contracts.Workspace{}, ErrStopping
	}
	if o.handover {
		return nil, contracts.Workspace{}, ErrHandover
	}
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return nil, contracts.Workspace{}, err
	}
	o.runAdmissions[workspace]++
	return &workspaceAdmission{o: o, workspace: workspace, active: true}, w, nil
}

// releaseLocked drops this admission from the busy set. The caller holds
// o.runMu and has already registered the fileRun when promoting.
func (a *workspaceAdmission) releaseLocked() {
	if !a.active {
		return
	}
	a.active = false
	if count := a.o.runAdmissions[a.workspace]; count > 1 {
		a.o.runAdmissions[a.workspace] = count - 1
	} else {
		delete(a.o.runAdmissions, a.workspace)
	}
}

func (a *workspaceAdmission) release() {
	a.o.runMu.Lock()
	defer a.o.runMu.Unlock()
	a.releaseLocked()
}

// Registration replaces collection under runMu. A run stays registered until
// the last batch has returned its device and finished the archive, even when
// it never acquired the device. Empty workspace selects the whole Engine.
func (o *Orchestrator) runsBusyLocked(workspace string) bool {
	if o.runAdmissions[workspace] > 0 || (workspace == "" && len(o.runAdmissions) != 0) {
		return true
	}
	busy := false
	o.fileRuns.Range(func(_, value any) bool {
		busy = workspace == "" || value.(*fileRun).workspace == workspace
		return !busy
	})
	return busy
}
