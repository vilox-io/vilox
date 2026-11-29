package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

// A positive terminal receipt belongs to this exact entry. Another source's
// active manager, or an absent manager, says nothing about its unread tail.
type hostCaptureEntryRetirement struct {
	Operation iossimcapture.ConfigureOperation
	Request   iossimcapture.RegistryRequest
	Result    iossimcapture.Status
}

type hostCaptureRegistryRetirement struct {
	Request   iossimcapture.RegistryRequest
	Operation iossimcapture.ConfigureOperation
	Result    iossimcapture.Status
}

func hostCaptureEntryRetired(r hostCaptureRecord) bool {
	q := r.Retirement
	if q == nil || q.Operation.BuildIdentity != r.Component.Identity || q.Operation.Action != "remove" || q.Operation.ConfigurationHash != captureHash(q.Request) || q.Operation.Process == nil || q.Request.Registry.RegistryID != r.Registry.RegistryID || q.Request.Registry.RegistryEpoch != r.Registry.RegistryEpoch || q.Request.Registry.ProviderEpoch != r.Registry.ProviderEpoch || q.Request.Action != "remove" || q.Request.OperationID != q.Operation.ID || q.Request.CaptureID != r.ID || q.Request.SessionID != r.SessionID || q.Request.Generation != r.Configuration.Generation || q.Request.ConfigurationHash != iossimcapture.ConfigurationIdentity(r.Configuration) {
		return false
	}
	status := q.Result
	if r.StoppedLoss != nil {
		return hostCaptureStoppedLossValid(r) && q.Request.LossRetirement != nil && status.StoppedLossTerminal != nil && *q.Request.LossRetirement == *r.StoppedLoss.Result.StoppedLossTerminal && *status.StoppedLossTerminal == *q.Request.LossRetirement && status.OperationID == q.Operation.ID && status.OperationAction == "remove" && status.OperationState == "completed" && hostCaptureStatusOwner(r, status) == nil && !status.EntryPresent && status.Removed && status.EntryState == "removed" && status.Provider == nil && status.EntryTerminal == nil
	}
	if q.Request.LossRetirement != nil || status.StoppedLossTerminal != nil {
		return false
	}
	page := status.EntryTerminal
	return status.OperationID == q.Operation.ID && status.OperationAction == "remove" && status.OperationState == "completed" &&
		hostCaptureStatusOwner(r, status) == nil && !status.EntryPresent && status.Removed && status.EntryState == "removed" && page != nil &&
		page.CaptureID == r.ID && page.SessionID == r.SessionID && page.Generation == r.Configuration.Generation &&
		page.Drained && page.CallbacksJoined && page.ActiveFlows == 0 && r.SourceCursor != nil && r.SourceCursor.Drained &&
		r.SourceCursor.JournalID == page.JournalID && r.SourceCursor.After == page.Sequence && page.CommittedAfter == page.Sequence
}

// Membership is retained until the entry's source and bridge have joined.
// The last entry reserves shutdown before I/O; a concurrent add cannot enter a
// provider that this exact operation is about to stop. The caller holds the
// exact entry lock. The registry gate covers only reservation and dispatch.
func (n *Netplane) finishHostCaptureLease(ctx context.Context, s Session, r hostCaptureRecord) error {
	if r.Pending != "" || r.BridgeJoinedAt == "" && !hostCaptureSourceRetiredWithoutBridge(r) || r.State != "prepared" && (r.State != "removed" || !hostCaptureEntryRetired(r)) {
		return errors.New("HOST_CAPTURE_SOURCE_RETIREMENT_UNCONFIRMED")
	}
	for {
		n.hostCaptureRegistryMu.Lock()
		var existing hostCaptureRegistry
		_, existingErr := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &existing)
		n.hostCaptureRegistryMu.Unlock()
		if existingErr != nil {
			return existingErr
		}
		if existing.ShutdownOperation != nil && existing.MutationID == existing.ShutdownOperation.ID && existing.MutationCaptureID == r.ID {
			return n.resumeHostCaptureRegistryShutdown(ctx, s, r)
		}
		if err := n.waitHostCaptureRegistryIdle(ctx); err != nil {
			return err
		}
		release, acquireErr := n.hostCaptureRegistryGate.acquire(ctx)
		if acquireErr != nil {
			return acquireErr
		}
		if err := ctx.Err(); err != nil {
			release()
			return err
		}
		n.hostCaptureRegistryMu.Lock()
		var registry hostCaptureRegistry
		rr, err := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry)
		if err != nil {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return err
		}
		if registry.ShutdownOperation != nil && registry.MutationID == registry.ShutdownOperation.ID && registry.MutationCaptureID == r.ID {
			n.hostCaptureRegistryMu.Unlock()
			release()
			continue
		}
		if registry.State == "stopping" || registry.MutationID != "" || registry.MutationCaptureID != "" {
			n.hostCaptureRegistryMu.Unlock()
			release()
			continue
		}
		member, ok := registry.Entries[r.ID]
		if !ok || member.WorkspaceID != r.WorkspaceID || member.SessionID != r.SessionID || registry.Identity.RegistryID != r.Registry.RegistryID || registry.Identity.RegistryEpoch != r.Registry.RegistryEpoch {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return errors.New("HOST_CAPTURE_LEASE_OWNER_CHANGED")
		}
		last := len(registry.Entries) == 1
		if !last {
			err = n.commitHostCaptureLeaseClosed(ctx, s, r, registry, rr, false)
			n.hostCaptureRegistryMu.Unlock()
			release()
			return err
		}
		if registry.Identity.ProviderEpoch == "" {
			// No add was ever dispatched for any entry in this registry generation.
			err = n.commitHostCaptureLeaseClosed(ctx, s, r, registry, rr, true)
			n.hostCaptureRegistryMu.Unlock()
			release()
			return err
		}
		request := n.hostCaptureRequest(r, "shutdown")
		request.OperationID = store.ID("host_capture_shutdown")
		request.Registry = registry.Identity
		operation, opErr := r.Component.NewRegistryOperation(n.DB.Root, request.OperationID, request)
		if opErr != nil {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return opErr
		}
		registry.ShutdownRequest, registry.ShutdownOperation = &request, &operation
		registry.State, registry.MutationID, registry.MutationCaptureID = "stopping", operation.ID, r.ID
		if err = n.DB.Batch(ctx, []store.Doc{{Kind: "host_capture_registry", ID: hostCaptureRegistryID, Value: registry, Expected: &rr}}, "network.host_capture_registry_shutdown_intent", r.ID, nil); err != nil {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return err
		}
		n.hostCaptureRegistryMu.Unlock()
		err = r.Component.LaunchRegistry(ctx, request, operation, func(admitted iossimcapture.ConfigureOperation) error {
			n.hostCaptureRegistryMu.Lock()
			defer n.hostCaptureRegistryMu.Unlock()
			var current hostCaptureRegistry
			rev, err := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &current)
			if err != nil {
				return err
			}
			if current.MutationID != operation.ID || current.ShutdownRequest == nil || captureHash(*current.ShutdownRequest) != captureHash(request) {
				return errors.New("HOST_CAPTURE_REGISTRY_SHUTDOWN_OWNER_CHANGED")
			}
			current.ShutdownOperation = &admitted
			return n.DB.Batch(ctx, []store.Doc{{Kind: "host_capture_registry", ID: hostCaptureRegistryID, Value: current, Expected: &rev}}, "network.host_capture_registry_writer_admitted", r.ID, nil)
		})
		if err != nil {
			var launch *iossimcapture.ConfigureLaunchError
			var admission *iossimcapture.ConfigureAdmissionError
			if errors.As(err, &launch) || errors.As(err, &admission) {
				persistCtx, cancel := capturePersistence(ctx)
				n.hostCaptureRegistryMu.Lock()
				var current hostCaptureRegistry
				rev, loadErr := n.DB.Get(persistCtx, "host_capture_registry", hostCaptureRegistryID, &current)
				var admitted *iossimcapture.ConfigureOperation
				if admission != nil {
					admitted = &admission.Operation
				}
				if loadErr == nil && current.MutationID == operation.ID && current.ShutdownOperation != nil && current.ShutdownOperation.Process == nil &&
					(admitted == nil || admitted.Process != nil) {
					rejected := *current.ShutdownOperation
					if admitted != nil {
						expected := rejected
						expected.Process = admitted.Process
						if captureHash(expected) != captureHash(*admitted) {
							loadErr = errors.New("HOST_CAPTURE_REGISTRY_ADMISSION_OWNER_CHANGED")
						} else {
							rejected = *admitted
						}
					}
					if loadErr == nil {
						current.ShutdownHistory = append(current.ShutdownHistory, rejected)
					}
					current.ShutdownRequest, current.ShutdownOperation = nil, nil
					current.State, current.MutationID, current.MutationCaptureID = "running", "", ""
					if loadErr == nil {
						loadErr = n.DB.Batch(persistCtx, []store.Doc{{Kind: "host_capture_registry", ID: hostCaptureRegistryID, Value: current, Expected: &rev}}, "network.host_capture_registry_not_dispatched", r.ID, nil)
					}
				} else if loadErr == nil {
					loadErr = errors.New("HOST_CAPTURE_REGISTRY_SHUTDOWN_OWNER_CHANGED")
				}
				n.hostCaptureRegistryMu.Unlock()
				cancel()
				release()
				return errors.Join(err, loadErr)
			}
			release()
			return err
		}
		release()
		return n.resumeHostCaptureRegistryShutdown(ctx, s, r)
	}
}

// The shutdown child is queried by its original durable operation. No gate or
// mutex is held while a human may still be deciding the system authorization.
func (n *Netplane) resumeHostCaptureRegistryShutdown(ctx context.Context, s Session, r hostCaptureRecord) error {
	n.hostCaptureRegistryMu.Lock()
	var registry hostCaptureRegistry
	_, err := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry)
	n.hostCaptureRegistryMu.Unlock()
	if err != nil {
		return err
	}
	if registry.State != "stopping" || registry.ShutdownRequest == nil || registry.ShutdownOperation == nil ||
		registry.MutationID != registry.ShutdownOperation.ID || registry.MutationCaptureID != r.ID {
		return errors.New("HOST_CAPTURE_REGISTRY_SHUTDOWN_OWNER_CHANGED")
	}
	if err = r.Component.WaitConfigure(ctx, *registry.ShutdownOperation); err != nil {
		return err
	}
	observation, err := r.Component.ReadConfigure(*registry.ShutdownOperation)
	if err != nil {
		return err
	}
	if !observation.Exited || observation.Receipt == nil || !observation.Receipt.Terminal || observation.Receipt.Outcome != "completed" || observation.Receipt.Result == nil {
		return errors.New("HOST_CAPTURE_REGISTRY_SHUTDOWN_UNCONFIRMED")
	}
	result := *observation.Receipt.Result
	if result.OperationID != registry.ShutdownOperation.ID || result.OperationAction != "shutdown" || result.OperationState != "completed" ||
		!result.InstalledConfiguration || !result.ConfigurationInactive(r.Component.Identity) || result.EntryCount != 0 ||
		result.RetiredRegistry.Registry != result.Registry || result.RetiredRegistry.OperationID != result.OperationID ||
		result.RetiredRegistry.Configuration.ComponentIdentity != r.Component.Identity || result.RetiredRegistry.Configuration.HostBoot != registry.HostBoot ||
		result.Registry.RegistryID != registry.Identity.RegistryID || result.Registry.RegistryEpoch != registry.Identity.RegistryEpoch || result.Registry.ProviderEpoch != registry.Identity.ProviderEpoch {
		return errors.New("HOST_CAPTURE_REGISTRY_SHUTDOWN_UNCONFIRMED")
	}
	n.hostCaptureRegistryMu.Lock()
	defer n.hostCaptureRegistryMu.Unlock()
	rr, err := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry)
	if err != nil {
		return err
	}
	if len(registry.Entries) != 1 || registry.MutationID != result.OperationID || registry.MutationCaptureID != r.ID {
		return errors.New("HOST_CAPTURE_REGISTRY_SHUTDOWN_OWNER_CHANGED")
	}
	registry.ShutdownResult = &result
	return n.commitHostCaptureLeaseClosed(ctx, s, r, registry, rr, true)
}

// The whole directory is modified only inside the short mutation lock. Normal
// entry admission pins its separate lease, so another member's revision never
// invalidates an otherwise unchanged running source.
func (n *Netplane) commitHostCaptureLeaseClosed(ctx context.Context, s Session, r hostCaptureRecord, registry hostCaptureRegistry, rr int64, last bool) error {
	var current hostCaptureRecord
	revision, err := n.DB.GetInWorkspace(ctx, "host_capture", r.ID, r.WorkspaceID, &current)
	if err != nil {
		return err
	}
	if current.State != r.State || current.Pending != "" || current.BridgeJoinedAt == "" && !hostCaptureSourceRetiredWithoutBridge(current) || captureHash(current.Retirement) != captureHash(r.Retirement) {
		return errors.New("HOST_CAPTURE_SOURCE_RETIREMENT_CHANGED")
	}
	_, lr, err := n.hostCaptureLease(ctx, current)
	if err != nil {
		return err
	}
	resource := hostCaptureResource(r)
	var actual contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", resource.ResourceID, r.WorkspaceID, &actual)
	if err != nil {
		return err
	}
	if actual.Kind != resource.Kind || actual.OwnerID != resource.OwnerID || actual.DeviceID != resource.DeviceID || captureHash(actual.Metadata) != captureHash(resource.Metadata) || actual.Status == "closed" {
		return errors.New("HOST_CAPTURE_RESOURCE_OWNER_CHANGED")
	}
	if last && registry.Identity.ProviderEpoch != "" {
		if registry.ShutdownOperation == nil || registry.ShutdownRequest == nil || registry.ShutdownResult == nil {
			return errors.New("HOST_CAPTURE_REGISTRY_SHUTDOWN_UNCONFIRMED")
		}
		r.RegistryShutdown = &hostCaptureRegistryRetirement{Request: *registry.ShutdownRequest, Operation: *registry.ShutdownOperation, Result: *registry.ShutdownResult}
	}
	delete(registry.Entries, r.ID)
	if last {
		registry.State = "closed"
		registry.MutationID, registry.MutationCaptureID = "", ""
	}
	r.State = "closed"
	r.ProofRef = "host-capture-entry-closed:" + captureHash([]any{r.Registry, r.ID, r.Configuration.Generation, r.Retirement, r.BridgeJoinedAt, r.RegistryShutdown})
	resource.Status, resource.ProofRef = "closed", r.ProofRef
	return n.DB.Batch(ctx, []store.Doc{{Kind: "host_capture_registry", ID: hostCaptureRegistryID, Value: registry, Expected: &rr}, {Kind: "host_capture_lease", ID: r.ID, Workspace: r.WorkspaceID, Value: newHostCaptureLease(r), Expected: &lr}, {Kind: "host_capture", ID: r.ID, Workspace: r.WorkspaceID, Value: r, Expected: &revision}, {Kind: "closure", ID: resource.ResourceID, Workspace: r.WorkspaceID, Value: resource, Expected: &cr}}, "network.host_capture_closed", r.Configuration.Generation, map[string]any{"captureSourceId": r.ID, "registryId": r.Registry.RegistryID, "proofRef": r.ProofRef, "lastEntry": last, "eventsLost": r.LostEvents})
}

// This is an independent resource proof, not a replacement drain receipt. The
// original operation, source cursor and callback facts remain byte-for-byte data.
type hostCaptureSourceRetirement struct {
	RequestID, HostBoot, OriginalHash, FencedAt string
	Registry                                    iossimcapture.RegistryIdentity
	Writers                                     []iossimcapture.ControllerRetirementProof
	ConfigurationBefore, ConfigurationAfter     iossimcapture.Status
	Provider                                    *hostProviderAbsence
	BridgeJoinedAt, ProofRef                    string
}
type hostProviderAbsence struct {
	HostBoot, BuildIdentity, Executable, ExecutableSHA256 string
	StartedAt, FinishedAt                                 string
	Processes                                             []hostProviderProcessExclusion
	VanishedPIDs                                          []int
}
type hostProviderProcessExclusion struct {
	PID, UID             int
	ExecutablePathSHA256 string
}

func hostCaptureOriginalHash(r hostCaptureRecord) string {
	r.SourceRetirement = nil
	r.BridgeJoinedAt = ""
	r.ProofRef = ""
	return captureHash(r)
}
func hostCaptureSourceRetiredWithoutBridge(r hostCaptureRecord) bool {
	return r.Pending == "" && r.State == "removed" && hostCaptureEntryRetired(r)
}
func hostCaptureSourceProof(r hostCaptureRecord) string {
	q := r.SourceRetirement
	if q == nil || q.RequestID == "" || q.HostBoot == "" || q.FencedAt == "" || q.OriginalHash != hostCaptureOriginalHash(r) || q.Registry.RegistryID != r.Registry.RegistryID || q.Registry.RegistryEpoch != r.Registry.RegistryEpoch || q.Registry.ProviderEpoch != r.Registry.ProviderEpoch || q.Registry.RegistryRevision < r.Registry.RegistryRevision || q.Provider == nil || q.BridgeJoinedAt != r.BridgeJoinedAt || len(q.Writers) == 0 {
		return ""
	}
	if r.BridgeJoinedAt == "" && !hostCaptureSourceRetiredWithoutBridge(r) {
		return ""
	}
	p := q.Provider
	if p.HostBoot != q.HostBoot || p.BuildIdentity != r.Component.Identity || p.Executable == "" || len(p.ExecutableSHA256) != 64 || p.StartedAt == "" || p.FinishedAt == "" || len(p.Processes) == 0 {
		return ""
	}
	for _, status := range []iossimcapture.Status{q.ConfigurationBefore, q.ConfigurationAfter} {
		if !status.ConfigurationInactive(r.Component.Identity) {
			return ""
		}
	}
	if q.ConfigurationBefore.InstalledConfiguration != q.ConfigurationAfter.InstalledConfiguration || q.ConfigurationBefore.ManagementConfigurationHash != q.ConfigurationAfter.ManagementConfigurationHash {
		return ""
	}
	original := append([]iossimcapture.ConfigureOperation{}, r.ConfigureHistory...)
	if r.ConfigureOperation != nil {
		original = append(original, *r.ConfigureOperation)
	}
	if len(original) != len(q.Writers) {
		return ""
	}
	for i, operation := range original {
		proof := q.Writers[i]
		if operation.Process == nil || proof.OriginalOperationID != operation.ID || proof.OriginalProcess == nil || *proof.OriginalProcess != *operation.Process || !proof.NoController || proof.HostBoot != q.HostBoot || proof.BuildIdentity != r.Component.Identity {
			return ""
		}
	}
	value := *q
	value.ProofRef = ""
	expected := "host-capture-source-exited:" + captureHash(value)
	if q.ProofRef != expected || r.ProofRef != expected {
		return ""
	}
	return expected
}

// Called with the exact entry lock. A live configuration retains the original
// graceful-close path. Absence or an inert manager can authorize this branch only
// after a durable sole-registry fence and independent all-UID Provider absence.
func (n *Netplane) retireAbsentHostCaptureSource(ctx context.Context, s Session, r hostCaptureRecord) (bool, error) {
	if r.SourceRetirement != nil && r.SourceRetirement.ProofRef != "" {
		if hostCaptureSourceProof(r) == "" {
			return true, errors.New("HOST_CAPTURE_SOURCE_PROOF_CHANGED")
		}
		_, err := n.hostCaptureProofLocked(ctx, s)
		return true, err
	}
	before, err := r.Component.ObserveConfigurationInactive(ctx)
	if errors.Is(err, iossimcapture.ErrConfigurationPresent) && r.SourceRetirement == nil {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	if r.SourceRetirement == nil {
		if err = n.admitHostCaptureSourceRetirement(ctx, s, r, before); err != nil {
			return true, err
		}
		r, _, err = n.hostCaptureRecord(ctx, s)
		if err != nil {
			return true, err
		}
	}
	q := r.SourceRetirement
	if q == nil || q.OriginalHash != hostCaptureOriginalHash(r) {
		return true, errors.New("HOST_CAPTURE_SOURCE_RETIREMENT_CHANGED")
	}
	provider, err := observeHostProviderAbsent(ctx, r.Component, q.HostBoot)
	if err != nil {
		return true, err
	}
	// Presence is mandatory until this owner has actually joined the bridge. An
	// absent map entry alone cannot reconstruct a previous Engine's close proof.
	// A provider-removed entry may instead use its exact drained terminal page:
	// callbacks have joined, active flows are zero, and no bridge ever accepted
	// a socket in this lifetime.
	if r.BridgeJoinedAt == "" {
		n.mu.Lock()
		present := n.hostCaptureBridges[r.ID] != nil
		n.mu.Unlock()
		if !present {
			if !hostCaptureSourceRetiredWithoutBridge(r) {
				return true, errors.New("HOST_CAPTURE_ENGINE_LIFETIME_CHANGED")
			}
		} else if err = n.closeHostCaptureBridge(ctx, r.ID); err != nil {
			return true, err
		}
		r, _, err = n.hostCaptureRecord(ctx, s)
		if err != nil {
			return true, err
		}
	}
	after, err := r.Component.ObserveConfigurationInactive(ctx)
	if err != nil {
		return true, err
	}
	boot, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return true, err
	}
	if boot != q.HostBoot {
		return true, errors.New("HOST_CAPTURE_HOST_BOOT_CHANGED")
	}
	return true, n.commitHostCaptureSourceRetirement(ctx, s, r, provider, after)
}

func (n *Netplane) hostCaptureSourceRetirementGuards(ctx context.Context, s Session, r hostCaptureRecord) (hostCaptureRegistry, int64, []store.Doc, error) {
	var registry hostCaptureRegistry
	rr, err := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry)
	if err != nil {
		return registry, rr, nil, err
	}
	member, present := registry.Entries[r.ID]
	if len(registry.Entries) != 1 || !present || member.WorkspaceID != r.WorkspaceID || member.SessionID != r.SessionID || member.DeviceID != r.DeviceID || registry.ComponentIdentity != r.Component.Identity || registry.Identity.RegistryID != r.Registry.RegistryID || registry.Identity.RegistryEpoch != r.Registry.RegistryEpoch || registry.Identity.ProviderEpoch != r.Registry.ProviderEpoch || registry.Identity.RegistryRevision < r.Registry.RegistryRevision || registry.HostBoot == "" {
		return registry, rr, nil, errors.New("HOST_CAPTURE_SOURCE_REGISTRY_OWNER_CHANGED")
	}
	var session Session
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &session)
	if err != nil {
		return registry, rr, nil, err
	}
	if !sameSessionControl(session, s) || sessionPrincipal(session) == "" || session.Capture.Facts.HostCaptureID != r.ID || session.Capture.ScopeHash != r.ScopeHash || captureHash(session.Capture.Scope) != r.ScopeHash || session.Capture.Grant.ScopeHash != r.ScopeHash || captureHash(session.Capture.Grant.Scope) != r.ScopeHash || session.Capture.Grant.ApprovedBy != sessionPrincipal(session) {
		return registry, rr, nil, errors.New("HOST_CAPTURE_SESSION_OWNER_CHANGED")
	}
	var device contracts.Device
	dr, err := n.DB.Get(ctx, "device", r.DeviceID, &device)
	if err != nil {
		return registry, rr, nil, err
	}
	if device.DeviceID != r.DeviceID || device.ActiveInputID != "" || device.PlatformIdentityRef != session.Capture.Scope.DeviceIdentity || device.BootIdentity != session.Capture.Scope.BootIdentity {
		return registry, rr, nil, errors.New("HOST_CAPTURE_SOURCE_DEVICE_BUSY_OR_CHANGED")
	}
	docs := []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Expected: &sr, ReadOnly: true}, {Kind: "device", ID: r.DeviceID, Expected: &dr, ReadOnly: true}}
	switch session.Owner.Kind {
	case "manual":
		if session.Owner.RunID != "" || device.HoldID != "" {
			return registry, rr, nil, errors.New("HOST_CAPTURE_SOURCE_DEVICE_BUSY_OR_CHANGED")
		}
	case "run":
		// CloseRun is called under the original run/device finalization gate.
		// Keep its hold until the source, endpoints and routes have all closed;
		// returning the Session to manual ownership first would form a cycle.
		var run contracts.Run
		_, err := n.DB.GetInWorkspace(ctx, "run", session.Owner.RunID, s.WorkspaceID, &run)
		if err != nil || run.RunID != session.Owner.RunID || run.WorkspaceID != s.WorkspaceID || run.NetworkSessions[r.DeviceID] != s.SessionID || !slices.Contains(run.DeviceIDs, r.DeviceID) || run.DefinitionHash != session.Owner.DefinitionHash || session.Capture.GrantedRunID != run.RunID || session.Capture.Scope.Authority.DefinitionHash != run.DefinitionHash {
			return registry, rr, nil, errors.Join(errors.New("HOST_CAPTURE_RUN_OWNER_CHANGED"), err)
		}
		var hold contracts.Hold
		hr, err := n.DB.GetInWorkspace(ctx, "hold", device.HoldID, s.WorkspaceID, &hold)
		if err != nil || hold.HoldID != device.HoldID || hold.WorkspaceID != s.WorkspaceID || hold.OwnerKind != "run" || hold.OwnerID != run.RunID || hold.DeviceID != device.DeviceID || hold.SessionID != device.SessionID || hold.Epoch != device.Epoch || (hold.State != "active" && hold.State != "needs_attention" && hold.State != "offline_hold") {
			return registry, rr, nil, errors.Join(errors.New("HOST_CAPTURE_RUN_OWNER_CHANGED"), err)
		}
		docs = append(docs, hostCaptureRunRetirementGuard(run, r.DeviceID, s.SessionID), store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: s.WorkspaceID, Expected: &hr, ReadOnly: true})
		for _, id := range run.AttemptIDs {
			var attempt contracts.Attempt
			ar, err := n.DB.GetInWorkspace(ctx, "attempt", id, s.WorkspaceID, &attempt)
			if err != nil || attempt.RunID != run.RunID {
				return registry, rr, nil, errors.Join(errors.New("HOST_CAPTURE_RUN_OWNER_CHANGED"), err)
			}
			if attempt.DeviceID != r.DeviceID {
				continue
			}
			if attempt.AttemptID != id || attempt.DefinitionHash != run.DefinitionHash || attempt.SealedAt == "" {
				return registry, rr, nil, errors.New("RUN_EXECUTION_NOT_CLOSED")
			}
			docs = append(docs, store.Doc{Kind: "attempt", ID: id, Workspace: s.WorkspaceID, Expected: &ar, ReadOnly: true})
			for suffix, kind := range map[string]string{":operations": "attempt_operations", ":worker": "worker_context"} {
				var closure contracts.ResourceClosure
				cr, err := n.DB.GetInWorkspace(ctx, "closure", id+suffix, s.WorkspaceID, &closure)
				if err != nil || closure.ResourceID != id+suffix || closure.OwnerScope != "attempt" || closure.OwnerID != id || closure.DeviceID != r.DeviceID || closure.Kind != kind || closure.Status != "closed" || closure.ProofRef == "" {
					return registry, rr, nil, errors.Join(errors.New("RUN_EXECUTION_NOT_CLOSED"), err)
				}
				docs = append(docs, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: s.WorkspaceID, Expected: &cr, ReadOnly: true})
			}
		}
	default:
		return registry, rr, nil, errors.New("HOST_CAPTURE_SESSION_OWNER_CHANGED")
	}
	return registry, rr, docs, nil
}

// A multi-device Run is one shared document. Another device finishing a cell
// must not turn this device's source retirement into a revision conflict.
func hostCaptureRunRetirementGuard(expected contracts.Run, deviceID, sessionID string) store.Doc {
	return store.Doc{Kind: "run", ID: expected.RunID, Workspace: expected.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var current contracts.Run
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if current.RunID != expected.RunID || current.WorkspaceID != expected.WorkspaceID ||
			current.DefinitionHash != expected.DefinitionHash || current.Kind != expected.Kind ||
			current.NetworkSessions[deviceID] != sessionID || !slices.Contains(current.DeviceIDs, deviceID) {
			return errors.New("HOST_CAPTURE_RUN_OWNER_CHANGED")
		}
		return nil
	}}
}

func (n *Netplane) admitHostCaptureSourceRetirement(ctx context.Context, s Session, r hostCaptureRecord, before iossimcapture.Status) error {
	// These are the original admitted mutation writers, not the containing GUI.
	operations := append([]iossimcapture.ConfigureOperation{}, r.ConfigureHistory...)
	if r.ConfigureOperation != nil {
		operations = append(operations, *r.ConfigureOperation)
	}
	if len(operations) == 0 {
		return errors.New("HOST_CAPTURE_ORIGINAL_WRITER_UNCONFIRMED")
	}
	writers := make([]iossimcapture.ControllerRetirementProof, 0, len(operations))
	for i := range operations {
		op := operations[i]
		if op.SessionID != r.SessionID || op.CaptureID != r.ID || op.BuildIdentity != r.Component.Identity || op.Registry.RegistryID != r.Registry.RegistryID || op.Registry.RegistryEpoch != r.Registry.RegistryEpoch {
			return errors.New("HOST_CAPTURE_ORIGINAL_WRITER_OWNER_CHANGED")
		}
		proof, err := r.Component.ObserveControllerRetired(ctx, &operations[i])
		if err != nil {
			return err
		}
		writers = append(writers, proof)
	}
	n.hostCaptureRegistryMu.Lock()
	defer n.hostCaptureRegistryMu.Unlock()
	registry, rr, docs, err := n.hostCaptureSourceRetirementGuards(ctx, s, r)
	if err != nil {
		return err
	}
	idleRegistry := registry.State == "running" && registry.MutationID == "" && registry.MutationCaptureID == ""
	// A failed original bootstrap may have no Provider epoch at all. Fence only
	// that exact admitted mutation after every original writer has exited; its
	// operation/result remain intact and the independent exit proofs still follow.
	op, request := r.ConfigureOperation, r.OperationRequest
	bootstrapMutation := registry.State == "reserved" && r.State == "prepared" && r.Pending == "add" &&
		registry.Identity.ProviderEpoch == "" && registry.Identity.RegistryRevision == 0 && r.Registry == registry.Identity &&
		op != nil && request != nil && request.Bootstrap && request.Action == "add" && op.Action == "add" &&
		request.OperationID == op.ID && r.SourceOperationID == op.ID && registry.MutationID == op.ID && registry.MutationCaptureID == r.ID &&
		request.Registry == registry.Identity && op.Registry == registry.Identity && op.HostBoot == registry.HostBoot &&
		request.SessionID == r.SessionID && request.CaptureID == r.ID && request.Generation == r.Configuration.Generation && op.Generation == r.Configuration.Generation &&
		request.Configuration != nil && captureHash(*request.Configuration) == captureHash(r.Configuration) &&
		request.ConfigurationHash == iossimcapture.ConfigurationIdentity(r.Configuration) && op.ConfigurationHash == captureHash(*request)
	if (!idleRegistry && !bootstrapMutation) || registry.ShutdownOperation != nil {
		return errors.New("HOST_CAPTURE_REGISTRY_MUTATION_PENDING")
	}
	for _, proof := range writers {
		if proof.HostBoot != registry.HostBoot {
			return errors.New("HOST_CAPTURE_HOST_BOOT_CHANGED")
		}
	}
	var actual hostCaptureRecord
	revision, err := n.DB.GetInWorkspace(ctx, "host_capture", r.ID, r.WorkspaceID, &actual)
	if err != nil {
		return err
	}
	if actual.SourceRetirement != nil || actual.ProofRef != "" {
		return errors.New("HOST_CAPTURE_SOURCE_RETIREMENT_CHANGED")
	}
	if err = n.loadHostCaptureCursor(ctx, &actual); err != nil {
		return err
	}
	if captureHash(actual) != captureHash(r) {
		return errors.New("HOST_CAPTURE_SOURCE_RETIREMENT_CHANGED")
	}
	lease, lr, err := n.hostCaptureLease(ctx, actual)
	if err != nil {
		return err
	}
	q := &hostCaptureSourceRetirement{RequestID: store.ID("host_capture_source_retirement"), HostBoot: registry.HostBoot, Registry: registry.Identity, OriginalHash: hostCaptureOriginalHash(r), FencedAt: store.Now(), Writers: writers, ConfigurationBefore: before}
	r.SourceRetirement = q
	registry.State, registry.MutationID, registry.MutationCaptureID = "stopping", q.RequestID, r.ID
	lease.State = "source_retiring"
	docs = append(docs, store.Doc{Kind: "host_capture_registry", ID: hostCaptureRegistryID, Value: registry, Expected: &rr}, store.Doc{Kind: "host_capture", ID: r.ID, Workspace: r.WorkspaceID, Value: r, Expected: &revision}, store.Doc{Kind: "host_capture_lease", ID: r.ID, Workspace: r.WorkspaceID, Value: lease, Expected: &lr})
	return n.DB.Batch(ctx, docs, "network.host_capture_source_retirement_fenced", r.ID, map[string]any{"captureSourceId": r.ID, "retirementId": q.RequestID})
}

func (n *Netplane) commitHostCaptureSourceRetirement(ctx context.Context, s Session, r hostCaptureRecord, provider hostProviderAbsence, after iossimcapture.Status) error {
	n.hostCaptureRegistryMu.Lock()
	defer n.hostCaptureRegistryMu.Unlock()
	registry, rr, docs, err := n.hostCaptureSourceRetirementGuards(ctx, s, r)
	if err != nil {
		return err
	}
	q := r.SourceRetirement
	if q == nil || registry.State != "stopping" || registry.MutationID != q.RequestID || registry.MutationCaptureID != r.ID || q.HostBoot != registry.HostBoot || q.Registry != registry.Identity || q.OriginalHash != hostCaptureOriginalHash(r) || r.BridgeJoinedAt == "" && !hostCaptureSourceRetiredWithoutBridge(r) {
		return errors.New("HOST_CAPTURE_SOURCE_RETIREMENT_CHANGED")
	}
	var actual hostCaptureRecord
	revision, err := n.DB.GetInWorkspace(ctx, "host_capture", r.ID, r.WorkspaceID, &actual)
	if err != nil {
		return err
	}
	if err = n.loadHostCaptureCursor(ctx, &actual); err != nil {
		return err
	}
	if captureHash(actual) != captureHash(r) {
		return errors.New("HOST_CAPTURE_SOURCE_RETIREMENT_CHANGED")
	}
	lease, lr, err := n.hostCaptureLease(ctx, actual)
	if err != nil {
		return err
	}
	if lease.State != "source_retiring" {
		return errors.New("HOST_CAPTURE_LEASE_OWNER_CHANGED")
	}
	want := hostCaptureResource(r)
	var closure contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", want.ResourceID, r.WorkspaceID, &closure)
	if err != nil {
		return err
	}
	if closure.Kind != want.Kind || closure.OwnerScope != want.OwnerScope || closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID || captureHash(closure.Metadata) != captureHash(want.Metadata) || closure.Status == "closed" {
		return errors.New("HOST_CAPTURE_RESOURCE_OWNER_CHANGED")
	}
	rootDocs, err := n.retireCaptureRootDocs(ctx, r.WorkspaceID, r.ID, r.Configuration.Generation)
	if err != nil {
		return err
	}
	q.Provider, q.ConfigurationAfter, q.BridgeJoinedAt = &provider, after, r.BridgeJoinedAt
	q.ProofRef = "host-capture-source-exited:" + captureHash(*q)
	r.ProofRef = q.ProofRef
	if hostCaptureSourceProof(r) == "" {
		return errors.New("HOST_CAPTURE_SOURCE_PROOF_UNCONFIRMED")
	}
	closure.Status, closure.ProofRef, closure.Reason = "closed", q.ProofRef, "owned whole Provider exited and host bridge joined; original drain and source journal remain unchanged"
	lease.State = "closed"
	delete(registry.Entries, r.ID)
	registry.State, registry.MutationID, registry.MutationCaptureID = "closed", "", ""
	docs = append(docs, rootDocs...)
	docs = append(docs, store.Doc{Kind: "host_capture_registry", ID: hostCaptureRegistryID, Value: registry, Expected: &rr}, store.Doc{Kind: "host_capture", ID: r.ID, Workspace: r.WorkspaceID, Value: r, Expected: &revision}, store.Doc{Kind: "host_capture_lease", ID: r.ID, Workspace: r.WorkspaceID, Value: lease, Expected: &lr}, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: r.WorkspaceID, Value: closure, Expected: &cr})
	return n.DB.Batch(ctx, docs, "network.host_capture_source_retired", r.ID, map[string]any{"captureSourceId": r.ID, "generation": r.Configuration.Generation, "proofRef": q.ProofRef, "originalOperationUnchanged": true})
}
