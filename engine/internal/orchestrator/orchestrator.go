package orchestrator

import (
	"context"
	"errors"
	"sync"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/deviceendpoint"
	"github.com/vilox-io/vilox/engine/internal/evidence"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/protocolsource"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/webview"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

type Orchestrator struct {
	Store          *store.Store
	Authority      *authority.Authority
	Evidence       *evidence.Store
	Net            *netplane.Netplane
	Workers        *workersup.Supervisor
	Model          *model.Gateway
	Providers      map[string]providers.Provider
	Endpoints      *deviceendpoint.Manager
	Protocol       *protocolsource.Manager
	WebViews       *webview.Manager
	RuntimeVersion string
	RuntimeBuildID string
	StartBatchLogs func(ctx context.Context, deviceID string, writeError func(error)) BatchLogSession
	runMu          sync.Mutex
	closing        bool
	runAdmissions  map[string]int
	stepTraces     sync.Map
	appCommits     sync.Map
	fileRuns       sync.Map
	queueMu        sync.Mutex
	deviceQueues   map[string]*deviceQueue
	queueStop      chan struct{}
	queueOnce      sync.Once
	queueWG        sync.WaitGroup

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
	return o.workspaceBusyLocked(workspace)
}

// WorkspaceExclusive serializes a workspace file change against run admission
// and refuses to proceed while a run is collecting files or a live run still
// owns the workspace.
func (o *Orchestrator) WorkspaceExclusive(workspace string, mutate func() error) error {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	if o.workspaceBusyLocked(workspace) {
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

func (o *Orchestrator) workspaceBusyLocked(workspace string) bool {
	if o.runAdmissions[workspace] > 0 {
		return true
	}
	busy := false
	o.fileRuns.Range(func(_, value any) bool {
		if value.(*fileRun).workspace == workspace {
			busy = true
			return false
		}
		return true
	})
	if busy {
		return true
	}
	o.queueMu.Lock()
	defer o.queueMu.Unlock()
	for _, queue := range o.deviceQueues {
		for _, item := range queue.items {
			if item.state.workspace == workspace {
				return true
			}
		}
	}
	return false
}
