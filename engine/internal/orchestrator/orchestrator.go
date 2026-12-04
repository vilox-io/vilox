package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/protocolsource"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/webview"
	"dev.vilox/engine/internal/workersup"
	"errors"
	"sync"
)

type Orchestrator struct {
	Store            *store.Store
	Authority        *authority.Authority
	Evidence         *evidence.Store
	Net              *netplane.Netplane
	Workers          *workersup.Supervisor
	Model            *model.Gateway
	Providers        map[string]providers.Provider
	Protocol         *protocolsource.Manager
	WebViews         *webview.Manager
	EnsureRunNetwork func(ctx context.Context, workspace, deviceID, definitionHash string) (string, error)
	RecordLogs       func(ctx context.Context, deviceID, path string) (func(), error)
	mu               sync.Mutex
	runMu            sync.Mutex
	closing          bool
	attemptLocks     sync.Map
	attemptOps       sync.Map
	stepTraces       sync.Map
	modelSessions    sync.Map
	agentActions     sync.Map
	runSteps         sync.Map
	appCommits       sync.Map
	fileRuns         sync.Map
	queueMu          sync.Mutex
	deviceQueues     map[string]*deviceQueue
	queueStop        chan struct{}
	queueOnce        sync.Once
	queueWG          sync.WaitGroup
}

type agentModelSession struct {
	config  model.Config
	session *model.Session
	err     error
}

// SetModel wires the single Engine model gateway after construction. Keeping
// this explicit prevents worker code from creating an out-of-band provider.
func (o *Orchestrator) SetModel(g *model.Gateway) { o.Model = g }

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

func New(s *store.Store, a *authority.Authority, e *evidence.Store, n *netplane.Netplane, w *workersup.Supervisor) *Orchestrator {
	o := &Orchestrator{Store: s, Authority: a, Evidence: e, Net: n, Workers: w, deviceQueues: map[string]*deviceQueue{}, queueStop: make(chan struct{})}
	return o
}
func (o *Orchestrator) Workspace(ctx context.Context, id string) (contracts.Workspace, error) {
	var w contracts.Workspace
	_, e := o.Store.Get(ctx, "workspace", id, &w)
	return w, e
}
