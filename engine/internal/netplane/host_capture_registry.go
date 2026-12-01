package netplane

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

const hostCaptureRegistryID = "macos-transparent-proxy"

var errHostCaptureRegistryMutationPending = errors.New("HOST_CAPTURE_REGISTRY_MUTATION_PENDING")

type hostCaptureRegistryMember struct{ WorkspaceID, SessionID, DeviceID string }
type hostCaptureRegistry struct {
	Identity                           iossimcapture.RegistryIdentity
	HostBoot, ComponentIdentity, State string
	Entries                            map[string]hostCaptureRegistryMember
	MutationID, MutationCaptureID      string
	ShutdownRequest                    *iossimcapture.RegistryRequest
	ShutdownOperation                  *iossimcapture.ConfigureOperation
	ShutdownResult                     *iossimcapture.Status
	ShutdownHistory                    []iossimcapture.ConfigureOperation
}
type hostCaptureLease struct {
	RegistryID, RegistryEpoch, ProviderEpoch, CaptureID, WorkspaceID, SessionID, DeviceID string
	Generation, ConfigurationHash, State                                                  string
}

func (n *Netplane) lockHostCapture(id string) func() {
	n.hostCaptureLocksMu.Lock()
	if n.hostCaptureLocks == nil {
		n.hostCaptureLocks = map[string]*sync.Mutex{}
	}
	lock := n.hostCaptureLocks[id]
	if lock == nil {
		lock = &sync.Mutex{}
		n.hostCaptureLocks[id] = lock
	}
	n.hostCaptureLocksMu.Unlock()
	lock.Lock()
	return lock.Unlock
}
func newHostCaptureLease(r hostCaptureRecord) hostCaptureLease {
	return hostCaptureLease{RegistryID: r.Registry.RegistryID, RegistryEpoch: r.Registry.RegistryEpoch, ProviderEpoch: r.Registry.ProviderEpoch, CaptureID: r.ID, WorkspaceID: r.WorkspaceID, SessionID: r.SessionID, DeviceID: r.DeviceID, Generation: r.Configuration.Generation, ConfigurationHash: iossimcapture.ConfigurationIdentity(r.Configuration), State: r.State}
}
func (n *Netplane) hostCaptureLease(ctx context.Context, r hostCaptureRecord) (hostCaptureLease, int64, error) {
	var lease hostCaptureLease
	revision, err := n.DB.GetInWorkspace(ctx, "host_capture_lease", r.ID, r.WorkspaceID, &lease)
	want := newHostCaptureLease(r)
	if err == nil && (lease.RegistryID != want.RegistryID || lease.RegistryEpoch != want.RegistryEpoch || lease.ProviderEpoch != want.ProviderEpoch || lease.CaptureID != want.CaptureID || lease.WorkspaceID != want.WorkspaceID || lease.SessionID != want.SessionID || lease.DeviceID != want.DeviceID || lease.Generation != want.Generation || lease.ConfigurationHash != want.ConfigurationHash) {
		err = errors.New("HOST_CAPTURE_LEASE_OWNER_CHANGED")
	}
	return lease, revision, err
}

// Called only under the short registry mutex.
func (n *Netplane) reserveHostCaptureRegistry(ctx context.Context, c iossimcapture.Component) (hostCaptureRegistry, store.Doc, error) {
	var registry hostCaptureRegistry
	revision, err := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry)
	doc := store.Doc{Kind: "host_capture_registry", ID: hostCaptureRegistryID}
	if errors.Is(err, store.ErrNotFound) {
		boot, bootErr := providers.ReadHostRuntimeBoot()
		if bootErr != nil {
			return registry, doc, bootErr
		}
		registry = hostCaptureRegistry{Identity: iossimcapture.RegistryIdentity{RegistryID: store.ID("host_registry"), RegistryEpoch: store.ID("host_registry_epoch")}, HostBoot: boot, ComponentIdentity: c.Identity, State: "reserved", Entries: map[string]hostCaptureRegistryMember{}}
		doc.CreateOnly = true
	} else if err != nil {
		return registry, doc, err
	} else {
		boot, bootErr := providers.ReadHostRuntimeBoot()
		if bootErr != nil {
			return registry, doc, bootErr
		}
		if registry.State == "closed" {
			if len(registry.Entries) != 0 || registry.MutationID != "" || registry.MutationCaptureID != "" {
				return registry, doc, errors.New("HOST_CAPTURE_REGISTRY_SHUTDOWN_UNCONFIRMED")
			}
			// commitHostCaptureLeaseClosed publishes this atomic terminal only
			// after source/bridge retirement and the last manager's shutdown.
			// The next lifetime has a new identity, component and host boot.
			registry = hostCaptureRegistry{Identity: iossimcapture.RegistryIdentity{RegistryID: store.ID("host_registry"), RegistryEpoch: store.ID("host_registry_epoch")}, HostBoot: boot, ComponentIdentity: c.Identity, State: "reserved", Entries: map[string]hostCaptureRegistryMember{}}
		} else {
			if registry.HostBoot != boot || registry.ComponentIdentity != c.Identity || registry.Identity.RegistryID == "" || registry.Identity.RegistryEpoch == "" {
				return registry, doc, errors.New("HOST_CAPTURE_REGISTRY_IDENTITY_CHANGED")
			}
			if registry.State == "stopping" || registry.State == "unresolved" || registry.MutationID != "" || registry.MutationCaptureID != "" {
				return registry, doc, errHostCaptureRegistryMutationPending
			}
		}
		doc.Expected = &revision
	}
	return registry, doc, nil
}

func (n *Netplane) hostCaptureRequest(r hostCaptureRecord, action string) iossimcapture.RegistryRequest {
	return iossimcapture.RegistryRequest{Action: action, Registry: r.Registry, SessionID: r.SessionID, CaptureID: r.ID, Generation: r.Configuration.Generation, ConfigurationHash: iossimcapture.ConfigurationIdentity(r.Configuration)}
}
func hostCaptureMembershipAction(action string) bool { return action == "add" || action == "remove" }

// The operation descriptor and membership reservation commit before stdin can
// release the exact request. Unknown children retain that reservation. The gate
// covers only the short reserve-and-dispatch admission; waiting for or
// reconciling a different capture's original child stays outside every mutex.
func (n *Netplane) launchHostCaptureOperation(ctx context.Context, s Session, r hostCaptureRecord, action string, wait bool) (hostCaptureRecord, error) {
	membership := hostCaptureMembershipAction(action)
	for {
		if membership {
			if err := n.waitHostCaptureRegistryIdle(ctx); err != nil {
				return r, err
			}
		}
		release := func() {}
		if membership {
			var err error
			release, err = n.hostCaptureRegistryGate.acquire(ctx)
			if err != nil {
				return r, err
			}
			if err = ctx.Err(); err != nil {
				release()
				return r, err
			}
		}

		n.hostCaptureRegistryMu.Lock()
		var registry hostCaptureRegistry
		var registryRevision int64
		if membership {
			var err error
			registryRevision, err = n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry)
			if err != nil {
				n.hostCaptureRegistryMu.Unlock()
				release()
				return r, err
			}
			if registry.State == "stopping" || registry.MutationID != "" || registry.MutationCaptureID != "" {
				n.hostCaptureRegistryMu.Unlock()
				release()
				continue
			}
		}
		var current hostCaptureRecord
		revision, err := n.DB.GetInWorkspace(ctx, "host_capture", r.ID, r.WorkspaceID, &current)
		if err != nil {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return r, err
		}
		if current.Pending != "" || current.SessionID != r.SessionID || current.Registry.RegistryID != r.Registry.RegistryID || current.Registry.RegistryEpoch != r.Registry.RegistryEpoch {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return r, errors.New("HOST_CAPTURE_OPERATION_OWNER_CHANGED")
		}
		lease, lr, err := n.hostCaptureLease(ctx, current)
		if err != nil {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return r, err
		}
		var session Session
		sr, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &session)
		if err != nil {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return r, err
		}
		if !sameSessionControl(session, s) || session.Capture.Facts.HostCaptureID != r.ID || session.Capture.ScopeHash != r.ScopeHash {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return r, errors.New("HOST_CAPTURE_SESSION_OWNER_CHANGED")
		}
		request := n.hostCaptureRequest(r, action)
		request.OperationID = store.ID("host_capture_" + action)
		if r.SourceCursor != nil {
			request.After, request.HighWatermark, request.JournalID = r.After, r.SourceCursor.HighWatermark, r.SourceCursor.JournalID
		}
		docs := []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Expected: &sr, ReadOnly: true}}
		if membership {
			member, ok := registry.Entries[r.ID]
			if !ok || member.WorkspaceID != r.WorkspaceID || member.SessionID != r.SessionID || member.DeviceID != r.DeviceID || registry.Identity.RegistryID != r.Registry.RegistryID || registry.Identity.RegistryEpoch != r.Registry.RegistryEpoch {
				n.hostCaptureRegistryMu.Unlock()
				release()
				return r, errors.New("HOST_CAPTURE_REGISTRY_ENTRY_OWNER_CHANGED")
			}
			request.Registry = registry.Identity
			request.Bootstrap = action == "add" && registry.Identity.ProviderEpoch == ""
			registry.MutationID, registry.MutationCaptureID = request.OperationID, r.ID
			docs = append(docs, store.Doc{Kind: "host_capture_registry", ID: hostCaptureRegistryID, Value: registry, Expected: &registryRevision})
		}
		if action == "add" {
			birthID, owner := session.BindingID, session.SessionID
			if session.Owner.Kind == "run" {
				birthID, owner = r.Configuration.Generation, session.Owner.RunID
			}
			var birth contracts.Binding
			br, readErr := n.DB.GetInWorkspace(ctx, "binding", birthID, r.WorkspaceID, &birth)
			if readErr != nil {
				n.hostCaptureRegistryMu.Unlock()
				release()
				return r, readErr
			}
			if birth.BindingID != birthID || birth.SessionID != r.SessionID || birth.DeviceID != r.DeviceID || birth.OwnerScope != session.Owner.Kind || birth.OwnerID != owner || !birth.Ready || birth.State != "active" {
				n.hostCaptureRegistryMu.Unlock()
				release()
				return r, errors.New("HOST_CAPTURE_SOURCE_BIRTH_BINDING_CHANGED")
			}
			docs = append(docs, store.Doc{Kind: "binding", ID: birth.BindingID, Workspace: r.WorkspaceID, Expected: &br, ReadOnly: true})
			request.Configuration = &r.Configuration
		}
		operation, err := r.Component.NewRegistryOperation(n.DB.Root, request.OperationID, request)
		if err != nil {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return r, err
		}
		if r.ConfigureOperation != nil {
			r.ConfigureHistory = append(r.ConfigureHistory, *r.ConfigureOperation)
		}
		r.Pending, r.ConfigureStage, r.ErrorCode = action, "launching", ""
		r.ConfigureOperation, r.OperationRequest = &operation, &request
		if action == "add" {
			r.SourceOperationID = operation.ID
			r.SourceCursor = nil
			r.After = 0
			r.Connections = nil
		}
		lease = newHostCaptureLease(r)
		lease.State = action + "_pending"
		docs = append(docs, store.Doc{Kind: "host_capture", ID: r.ID, Workspace: r.WorkspaceID, Value: r, Expected: &revision}, store.Doc{Kind: "host_capture_lease", ID: r.ID, Workspace: r.WorkspaceID, Value: lease, Expected: &lr})
		err = n.DB.Batch(ctx, docs, "network.host_capture_operation_intent", r.ID, map[string]any{"operationId": operation.ID, "action": action, "registryId": r.Registry.RegistryID})
		n.hostCaptureRegistryMu.Unlock()
		if err != nil {
			release()
			return r, err
		}
		err = r.Component.LaunchRegistry(ctx, request, operation, func(admitted iossimcapture.ConfigureOperation) error {
			// Child startup is not protected by hostCaptureRegistryMu. The source
			// bridge may advance the capture record while the writer starts, so
			// the pre-launch revision cannot be the admission CAS. Re-read the
			// same reserved operation now and persist the complete child identity
			// against its current revision.
			var current hostCaptureRecord
			currentRevision, readErr := n.DB.GetInWorkspace(ctx, "host_capture", r.ID, r.WorkspaceID, &current)
			if readErr != nil {
				return readErr
			}
			if current.SessionID != r.SessionID || current.DeviceID != r.DeviceID || current.Pending != action || current.ConfigureOperation == nil || current.ConfigureOperation.ID != operation.ID || current.ConfigureOperation.Process != nil || current.OperationRequest == nil || captureHash(*current.OperationRequest) != captureHash(request) || current.SourceOperationID != r.SourceOperationID || current.Configuration.Generation != r.Configuration.Generation || current.Registry != r.Registry || current.LostEvents {
				return errors.New("HOST_CAPTURE_ADMISSION_OWNER_CHANGED")
			}
			current.ConfigureOperation = &admitted
			var latest Session
			sessionRevision, readErr := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &latest)
			if readErr != nil {
				return readErr
			}
			if !sameSessionControl(latest, s) || latest.Capture.Facts.HostCaptureID != r.ID || latest.Capture.ScopeHash != r.ScopeHash {
				return errors.New("HOST_CAPTURE_SESSION_OWNER_CHANGED")
			}
			r = current
			admittedDocs := []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Expected: &sessionRevision, ReadOnly: true}, {Kind: "host_capture", ID: current.ID, Workspace: current.WorkspaceID, Value: current, Expected: &currentRevision}}
			if action == "add" {
				return n.admitHostCaptureAddServing(ctx, s, current, admittedDocs)
			}
			return n.DB.Batch(ctx, admittedDocs, "network.host_capture_writer_admitted", current.ID, nil)
		})
		if err != nil {
			var launch *iossimcapture.ConfigureLaunchError
			var admission *iossimcapture.ConfigureAdmissionError
			if errors.As(err, &launch) {
				n.fenceHostCaptureBridge(r.ID)
				persistCtx, cancel := capturePersistence(ctx)
				persistErr := n.rejectHostCaptureLaunch(persistCtx, current, r)
				cancel()
				if persistErr != nil {
					release()
					return r, errors.Join(err, persistErr)
				}
			} else if errors.As(err, &admission) {
				n.fenceHostCaptureBridge(r.ID)
				persistCtx, cancel := capturePersistence(ctx)
				persistErr := n.rejectHostCaptureAdmission(persistCtx, current, r, admission.Operation)
				cancel()
				if persistErr != nil {
					release()
					return r, errors.Join(err, persistErr)
				}
			}
			release()
			return r, err
		}
		release()
		break
	}
	if !wait {
		return r, iossimcapture.ErrConfigurePending
	}
	if err := r.Component.WaitConfigure(ctx, *r.ConfigureOperation); err != nil {
		return r, err
	}
	if err := n.reconcileHostCaptureOperation(ctx, &r); err != nil {
		return r, err
	}
	return r, nil
}

func (n *Netplane) completeHostCaptureOperation(ctx context.Context, r *hostCaptureRecord, status iossimcapture.Status) error {
	request := r.OperationRequest
	if request == nil || r.ConfigureOperation == nil || request.OperationID != r.ConfigureOperation.ID || status.OperationID != request.OperationID || status.OperationAction != request.Action || status.OperationState != "completed" {
		return errors.New("HOST_CAPTURE_OPERATION_RECEIPT_CHANGED")
	}
	if err := hostCaptureStatusOwner(*r, status); err != nil {
		return err
	}
	switch request.Action {
	case "add":
		if !status.EntryPresent || status.EntryState != "active" || status.Provider == nil || status.Status != 3 || !status.Enabled {
			return errors.New("HOST_CAPTURE_CONFIGURE_UNCONFIRMED")
		}
		r.State = "active"
	case "drain":
		if status.Provider == nil || !status.Provider.Drained || !status.Provider.CallbacksJoined || status.Provider.ActiveFlows != 0 {
			return errors.New("HOST_CAPTURE_DRAIN_UNCONFIRMED")
		}
		r.State = "drained"
	case "stop":
		if !status.EntryPresent || status.EntryState != "detached" || status.Provider == nil || !status.Provider.Drained || !status.Provider.CallbacksJoined {
			return errors.New("HOST_CAPTURE_STOP_UNCONFIRMED")
		}
		r.State = "detached"
	case "remove":
		if !status.Removed || status.EntryPresent || status.EntryState != "removed" || status.EntryTerminal == nil || !status.EntryTerminal.Drained || !status.EntryTerminal.CallbacksJoined || status.EntryTerminal.ActiveFlows != 0 {
			return errors.New("HOST_CAPTURE_REMOVE_UNCONFIRMED")
		}
		r.State = "removed"
	default:
		return errors.New("HOST_CAPTURE_OPERATION_INVALID")
	}
	r.Registry = status.Registry
	if err := n.loadHostCaptureCursor(ctx, r); err != nil {
		return err
	}
	page := status.Provider
	if page == nil {
		page = status.EntryTerminal
	}
	if page == nil {
		return errors.New("HOST_CAPTURE_SOURCE_READBACK_REQUIRED")
	}
	if err := n.hostCaptureEvents(ctx, r, page); err != nil {
		return err
	}
	if request.Action == "remove" && (r.SourceCursor == nil || !r.SourceCursor.Drained || r.SourceCursor.After != page.Sequence || page.CommittedAfter != page.Sequence) {
		return errors.New("HOST_CAPTURE_FINAL_CURSOR_UNCONFIRMED")
	}
	return n.commitHostCaptureOperation(ctx, r, status)
}

// Publishes a settled operation. The caller holds the capture's lock and has
// already applied any journal page carried by the operation result.
func (n *Netplane) commitHostCaptureOperation(ctx context.Context, r *hostCaptureRecord, status iossimcapture.Status) error {
	request := r.OperationRequest
	n.hostCaptureRegistryMu.Lock()
	defer n.hostCaptureRegistryMu.Unlock()
	var current hostCaptureRecord
	revision, err := n.DB.GetInWorkspace(ctx, "host_capture", r.ID, r.WorkspaceID, &current)
	if err != nil {
		return err
	}
	if current.ConfigureOperation == nil || current.ConfigureOperation.ID != request.OperationID || current.Pending != request.Action || current.OperationRequest == nil || captureHash(*current.OperationRequest) != captureHash(*request) {
		return errors.New("HOST_CAPTURE_OPERATION_OWNER_CHANGED")
	}
	_, lr, err := n.hostCaptureLease(ctx, current)
	if err != nil {
		return err
	}
	docs := []store.Doc{}
	if hostCaptureMembershipAction(request.Action) {
		var registry hostCaptureRegistry
		rr, err := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry)
		if err != nil {
			return err
		}
		if registry.MutationID != request.OperationID || registry.MutationCaptureID != r.ID || registry.Identity.RegistryID != status.Registry.RegistryID || registry.Identity.RegistryEpoch != status.Registry.RegistryEpoch || registry.Identity.ProviderEpoch != "" && registry.Identity.ProviderEpoch != status.Registry.ProviderEpoch || status.Registry.ProviderEpoch == "" || status.Registry.RegistryRevision < registry.Identity.RegistryRevision {
			return errors.New("HOST_CAPTURE_REGISTRY_RECEIPT_CHANGED")
		}
		registry.Identity = status.Registry
		registry.MutationID, registry.MutationCaptureID = "", ""
		registry.State = "running"
		docs = append(docs, store.Doc{Kind: "host_capture_registry", ID: hostCaptureRegistryID, Value: registry, Expected: &rr})
	}
	r.Pending = ""
	r.LastResult = &status
	docs = append(docs, store.Doc{Kind: "host_capture", ID: r.ID, Workspace: r.WorkspaceID, Value: *r, Expected: &revision}, store.Doc{Kind: "host_capture_lease", ID: r.ID, Workspace: r.WorkspaceID, Value: newHostCaptureLease(*r), Expected: &lr})
	if request.Action == "add" {
		n.mu.Lock()
		defer n.mu.Unlock()
	}
	if err = n.DB.Batch(ctx, docs, "network.host_capture_operation_completed", r.ID, map[string]any{"operationId": request.OperationID, "action": request.Action, "registryId": r.Registry.RegistryID}); err != nil {
		return err
	}
	if request.Action == "add" {
		return n.activateHostCaptureBridgeLocked(*r)
	}
	return nil
}

// An entry operation the provider provably never applied releases only its
// pending intent. The original descriptor stays on the record until the next
// operation moves it into ConfigureHistory.
func (n *Netplane) releaseHostCaptureUnappliedOperation(ctx context.Context, r *hostCaptureRecord) error {
	n.hostCaptureRegistryMu.Lock()
	defer n.hostCaptureRegistryMu.Unlock()
	var current hostCaptureRecord
	revision, err := n.DB.GetInWorkspace(ctx, "host_capture", r.ID, r.WorkspaceID, &current)
	if err != nil {
		return err
	}
	if current.ConfigureOperation == nil || r.ConfigureOperation == nil || current.ConfigureOperation.ID != r.ConfigureOperation.ID || current.Pending != r.Pending || hostCaptureMembershipAction(current.Pending) || current.OperationRequest == nil || captureHash(*current.OperationRequest) != captureHash(*r.OperationRequest) {
		return errors.New("HOST_CAPTURE_OPERATION_OWNER_CHANGED")
	}
	_, lr, err := n.hostCaptureLease(ctx, current)
	if err != nil {
		return err
	}
	operationID, action := r.ConfigureOperation.ID, r.Pending
	docs := []store.Doc{}
	r.Pending = ""
	docs = append(docs, store.Doc{Kind: "host_capture", ID: r.ID, Workspace: r.WorkspaceID, Value: *r, Expected: &revision}, store.Doc{Kind: "host_capture_lease", ID: r.ID, Workspace: r.WorkspaceID, Value: newHostCaptureLease(*r), Expected: &lr})
	return n.DB.Batch(ctx, docs, "network.host_capture_operation_not_applied", r.ID, map[string]any{"operationId": operationID, "action": action, "registryId": r.Registry.RegistryID})
}

// Start failed before a child existed; no writer reached configuration input.
func (n *Netplane) rejectHostCaptureLaunch(ctx context.Context, previous, dispatched hostCaptureRecord) error {
	return n.rejectHostCaptureUnstarted(ctx, previous, dispatched, nil, nil)
}

func (n *Netplane) rejectHostCaptureBeforeEffects(ctx context.Context, dispatched hostCaptureRecord, observation iossimcapture.ConfigureObservation) error {
	return n.rejectHostCaptureUnstarted(ctx, dispatched, dispatched, &observation, nil)
}

func (n *Netplane) rejectHostCaptureAdmission(ctx context.Context, previous, dispatched hostCaptureRecord, admitted iossimcapture.ConfigureOperation) error {
	return n.rejectHostCaptureUnstarted(ctx, previous, dispatched, nil, &admitted)
}

// A joined child may also prove rejection in the controller's read-only prefix,
// or the owner may prove from the provider's registry that an add was rejected.
// All cases roll back only the unconsumed birth reservation, never a live entry.
func (n *Netplane) rejectHostCaptureUnstarted(
	ctx context.Context,
	previous, dispatched hostCaptureRecord,
	beforeEffects *iossimcapture.ConfigureObservation,
	admission *iossimcapture.ConfigureOperation,
) error {
	n.hostCaptureRegistryMu.Lock()
	defer n.hostCaptureRegistryMu.Unlock()
	var current hostCaptureRecord
	revision, err := n.DB.GetInWorkspace(ctx, "host_capture", dispatched.ID, dispatched.WorkspaceID, &current)
	if err != nil {
		return err
	}
	if current.ConfigureOperation == nil || dispatched.ConfigureOperation == nil || current.ConfigureOperation.ID != dispatched.ConfigureOperation.ID {
		return errors.New("HOST_CAPTURE_LAUNCH_OWNER_CHANGED")
	}
	if admission != nil {
		if beforeEffects != nil || admission.Process == nil || current.ConfigureOperation.Process != nil {
			return errors.New("HOST_CAPTURE_ADMISSION_OWNER_CHANGED")
		}
		expected := *current.ConfigureOperation
		expected.Process = admission.Process
		if captureHash(expected) != captureHash(*admission) {
			return errors.New("HOST_CAPTURE_ADMISSION_OWNER_CHANGED")
		}
		current.ConfigureOperation = admission
		previous = current
		previous.Pending, previous.ConfigureStage = "", ""
		previous.ErrorCode = "HOST_CAPTURE_OPERATION_NOT_DISPATCHED"
	} else if beforeEffects == nil {
		if current.ConfigureOperation.Process != nil {
			return errors.New("HOST_CAPTURE_LAUNCH_OWNER_CHANGED")
		}
	} else {
		if beforeEffects.BeforeEffectsFailure == nil || beforeEffects.Receipt == nil || !beforeEffects.Exited || beforeEffects.ExitCode == nil || current.ConfigureOperation.Process == nil || captureHash(current.ConfigureOperation) != captureHash(dispatched.ConfigureOperation) {
			return errors.New("HOST_CAPTURE_BEFORE_EFFECT_OWNER_CHANGED")
		}
		request := current.OperationRequest
		if request == nil || captureHash(request) != captureHash(dispatched.OperationRequest) || captureHash(request) != current.ConfigureOperation.ConfigurationHash || request.Action != "add" || request.Registry != current.Registry || request.OperationID != current.ConfigureOperation.ID || current.SourceOperationID != current.ConfigureOperation.ID {
			return errors.New("HOST_CAPTURE_BEFORE_EFFECT_OWNER_CHANGED")
		}
		if current.Pending != "add" || current.State != "prepared" || captureHash(current.Configuration) != captureHash(dispatched.Configuration) || current.After != 0 || len(current.Connections) != 0 || current.LostEvents {
			return errors.New("HOST_CAPTURE_BEFORE_EFFECT_OWNER_CHANGED")
		}
		var cursor hostCaptureSourceCursor
		if _, err := n.DB.GetInWorkspace(ctx, "host_capture_source_cursor", hostCaptureCursorID(&current), current.WorkspaceID, &cursor); !errors.Is(err, store.ErrNotFound) {
			if err != nil {
				return err
			}
			return errors.New("HOST_CAPTURE_SOURCE_ALREADY_OBSERVED")
		}
		previous = current
		previous.Pending, previous.ConfigureStage = "", "failed"
		previous.ErrorCode = beforeEffects.BeforeEffectsFailure.Domain
	}
	lease, lr, err := n.hostCaptureLease(ctx, current)
	if err != nil {
		return err
	}
	if beforeEffects != nil && lease.State != "add_pending" {
		return errors.New("HOST_CAPTURE_BEFORE_EFFECT_LEASE_CHANGED")
	}
	docs := []store.Doc{}
	if dispatched.Pending == "add" {
		// Keep rules publication out of this exact reservation rollback;
		// neither admitted proof permits deletion of a live source.
		n.mu.Lock()
		defer n.mu.Unlock()
		if bridge := n.hostCaptureBridges[current.ID]; bridge != nil {
			bridge.addServing = nil
		}
		if beforeEffects != nil {
			if bridge := n.hostCaptureBridges[current.ID]; bridge != nil && (bridge.generation != "" || len(bridge.connections) != 0) {
				return errors.New("HOST_CAPTURE_BRIDGE_ALREADY_ADMITTED")
			}
		}
		var session Session
		sr, err := n.DB.GetInWorkspace(ctx, "network_session", dispatched.SessionID, dispatched.WorkspaceID, &session)
		if err != nil {
			return err
		}
		if session.DeviceID != dispatched.DeviceID || session.Capture.Facts.HostCaptureID != dispatched.ID || session.Capture.ScopeHash != dispatched.ScopeHash {
			return errors.New("HOST_CAPTURE_SOURCE_BIRTH_OWNER_CHANGED")
		}
		docs = append(docs, store.Doc{Kind: "network_session", ID: session.SessionID, Workspace: session.WorkspaceID, Expected: &sr, ReadOnly: true})
	}
	if hostCaptureMembershipAction(dispatched.Pending) {
		var registry hostCaptureRegistry
		rr, err := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry)
		if err != nil {
			return err
		}
		if registry.MutationID != dispatched.ConfigureOperation.ID || registry.MutationCaptureID != dispatched.ID {
			return errors.New("HOST_CAPTURE_REGISTRY_RECEIPT_CHANGED")
		}
		if beforeEffects != nil {
			// A bootstrap add owns the reservation; any later add runs on a live registry.
			registryState := "running"
			if current.OperationRequest.Bootstrap {
				registryState = "reserved"
			}
			member, ok := registry.Entries[current.ID]
			if !ok || member.WorkspaceID != current.WorkspaceID || member.SessionID != current.SessionID || member.DeviceID != current.DeviceID || registry.Identity != current.Registry || registry.Identity != current.OperationRequest.Registry || registry.State != registryState {
				return errors.New("HOST_CAPTURE_BEFORE_EFFECT_REGISTRY_CHANGED")
			}
		}
		registry.MutationID, registry.MutationCaptureID = "", ""
		docs = append(docs, store.Doc{Kind: "host_capture_registry", ID: hostCaptureRegistryID, Value: registry, Expected: &rr})
	}
	// Retain the rejected descriptor for diagnosis without claiming it ran.
	if beforeEffects == nil {
		previous.ConfigureHistory = append(previous.ConfigureHistory, *dispatched.ConfigureOperation)
		previous.ErrorCode = "HOST_CAPTURE_OPERATION_NOT_DISPATCHED"
	}
	docs = append(docs, store.Doc{Kind: "host_capture", ID: previous.ID, Workspace: previous.WorkspaceID, Value: previous, Expected: &revision}, store.Doc{Kind: "host_capture_lease", ID: previous.ID, Workspace: previous.WorkspaceID, Value: newHostCaptureLease(previous), Expected: &lr})
	var evidence map[string]any
	if beforeEffects != nil {
		evidence = map[string]any{"operationId": current.ConfigureOperation.ID, "lastStage": beforeEffects.Receipt.LastStage, "errorDomain": beforeEffects.Receipt.ErrorDomain, "errorCode": beforeEffects.Receipt.ErrorCode, "writerExited": true}
	}
	return n.DB.Batch(ctx, docs, "network.host_capture_not_dispatched", previous.ID, evidence)
}

// finishHostCaptureLease drops the finished entry from the shared registry,
// closes its capture resource and, when it was the last member, asks the
// provider manager to shut down. Failures are logged: the capture is over, so
// there is no state to reconcile later.
func (n *Netplane) finishHostCaptureLease(ctx context.Context, s Session, r hostCaptureRecord) error {
	n.hostCaptureRegistryMu.Lock()
	var registry hostCaptureRegistry
	rr, err := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry)
	if err != nil {
		n.hostCaptureRegistryMu.Unlock()
		return err
	}
	member, ok := registry.Entries[r.ID]
	if !ok || member.WorkspaceID != r.WorkspaceID || member.SessionID != r.SessionID || member.DeviceID != r.DeviceID {
		n.hostCaptureRegistryMu.Unlock()
		return errors.New("HOST_CAPTURE_LEASE_OWNER_CHANGED")
	}
	delete(registry.Entries, r.ID)
	registry.MutationID, registry.MutationCaptureID = "", ""
	last := len(registry.Entries) == 0
	if last {
		registry.State = "closed"
	} else {
		registry.State = "running"
	}
	var current hostCaptureRecord
	revision, err := n.DB.GetInWorkspace(ctx, "host_capture", r.ID, r.WorkspaceID, &current)
	if err != nil {
		n.hostCaptureRegistryMu.Unlock()
		return err
	}
	if current.Pending != "" {
		n.hostCaptureRegistryMu.Unlock()
		return errors.New("HOST_CAPTURE_SOURCE_RETIREMENT_UNCONFIRMED")
	}
	current.State = "closed"
	current.ProofRef = "host-capture-retired:" + current.ID + ":" + current.Configuration.Generation
	closure := hostCaptureResource(current)
	closure.Status, closure.ProofRef = "closed", current.ProofRef
	var existing contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", closure.ResourceID, r.WorkspaceID, &existing)
	if err != nil {
		n.hostCaptureRegistryMu.Unlock()
		return err
	}
	docs := []store.Doc{
		{Kind: "host_capture_registry", ID: hostCaptureRegistryID, Value: registry, Expected: &rr},
		{Kind: "host_capture", ID: current.ID, Workspace: current.WorkspaceID, Value: current, Expected: &revision},
		{Kind: "closure", ID: closure.ResourceID, Workspace: r.WorkspaceID, Value: closure, Expected: &cr},
	}
	err = n.DB.Batch(ctx, docs, "network.host_capture_lease_closed", current.ID, map[string]any{"captureId": current.ID, "last": last})
	n.hostCaptureRegistryMu.Unlock()
	if err != nil {
		return err
	}
	if !last || registry.Identity.ProviderEpoch == "" {
		return nil
	}
	request := n.hostCaptureRequest(current, "shutdown")
	request.OperationID = store.ID("host_capture_shutdown")
	request.Registry = registry.Identity
	operation, err := current.Component.NewRegistryOperation(n.DB.Root, request.OperationID, request)
	if err != nil {
		slog.Warn("host capture registry shutdown unavailable", "captureId", current.ID, "error", err)
		return nil
	}
	if err = current.Component.LaunchRegistry(ctx, request, operation, func(iossimcapture.ConfigureOperation) error { return nil }); err != nil {
		slog.Warn("host capture registry shutdown failed", "captureId", current.ID, "error", err)
		return nil
	}
	if err = current.Component.WaitConfigure(ctx, operation); err != nil {
		slog.Warn("host capture registry shutdown unconfirmed", "captureId", current.ID, "error", err)
	}
	return nil
}
