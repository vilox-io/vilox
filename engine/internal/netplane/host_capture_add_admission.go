package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// This process-local permission serves only the original admitted add. It is
// never recovered as native activation and carries no invented ProviderEpoch.
type hostCaptureAddAdmission struct {
	operationHash, requestHash, generation string
	leaseHash, registryHash, bindingHash   string
}

// LaunchRegistry has checked the real writer identity and still owns its empty
// stdin. Commit that identity with the exact source anchors before allowing
// this writer's configuration to reach Native. n.mu also excludes rules/owner
// replacement between the CAS and publishing the in-memory permission.
func (n *Netplane) admitHostCaptureAddServing(ctx context.Context, s Session, r hostCaptureRecord, docs []store.Doc) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[s.SessionID]
	if n.shuttingDown || !listenerLive(l) || l.current == nil || l.closing || l.retiring {
		return errors.New("HOST_CAPTURE_SESSION_OWNER_CHANGED")
	}
	lease, lr, err := n.hostCaptureLease(ctx, r)
	if err != nil {
		return err
	}
	if err = validateHostCaptureAddWriter(r, lease); err != nil {
		return err
	}
	if err = n.hostCaptureRequestOwnerLocked(l, r, lease); err != nil {
		return err
	}
	admission, anchors, err := n.hostCaptureAddAnchorsLocked(ctx, l, r, lease)
	if err != nil {
		return err
	}
	docs = append(docs, store.Doc{Kind: "host_capture_lease", ID: r.ID, Workspace: r.WorkspaceID, Expected: &lr, ReadOnly: true})
	docs = append(docs, anchors...)
	if err = n.DB.Batch(ctx, docs, "network.host_capture_writer_admitted", r.ID, nil); err != nil {
		return err
	}
	n.hostCaptureBridges[r.ID].addServing = &admission
	return nil
}

func validateHostCaptureAddWriter(r hostCaptureRecord, lease hostCaptureLease) error {
	op, request := r.ConfigureOperation, r.OperationRequest
	if r.Pending != "add" || r.State != "prepared" && r.State != "detached" || r.ConfigureCancelRequested || r.ErrorCode != "" || lease.State != "add_pending" {
		return errors.New("HOST_CAPTURE_ADD_SERVING_NOT_ADMITTED")
	}
	if op == nil || request == nil || op.Process == nil || op.ID == "" || op.Action != "add" || request.Action != "add" || request.Configuration == nil {
		return errors.New("HOST_CAPTURE_ORIGINAL_WRITER_OWNER_CHANGED")
	}
	return nil
}

// n.mu is held. Read only the exact global membership, birth binding and typed
// root created by this add's intent. These guards join the writer CAS; later
// data admissions must still match the same immutable anchors.
func (n *Netplane) hostCaptureAddAnchorsLocked(ctx context.Context, l *listener, r hostCaptureRecord, lease hostCaptureLease) (hostCaptureAddAdmission, []store.Doc, error) {
	var registry hostCaptureRegistry
	rr, err := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry)
	if err != nil {
		return hostCaptureAddAdmission{}, nil, err
	}
	_, present := registry.Entries[r.ID]
	if !present || registry.MutationID != r.SourceOperationID || registry.MutationCaptureID != r.ID || registry.State != "reserved" && registry.State != "running" {
		return hostCaptureAddAdmission{}, nil, errors.New("HOST_CAPTURE_REGISTRY_ENTRY_OWNER_CHANGED")
	}
	s := l.session
	birthID := s.BindingID
	if s.Owner.Kind == "run" {
		birthID = r.Configuration.Generation
	}
	var birth contracts.Binding
	br, err := n.DB.GetInWorkspace(ctx, "binding", birthID, r.WorkspaceID, &birth)
	if err != nil {
		return hostCaptureAddAdmission{}, nil, err
	}
	if !birth.Ready || birth.State != "active" || l.current.ctx.Err() != nil {
		return hostCaptureAddAdmission{}, nil, errors.New("HOST_CAPTURE_SOURCE_BIRTH_BINDING_CHANGED")
	}
	admission := hostCaptureAddAdmission{operationHash: captureHash(*r.ConfigureOperation), requestHash: captureHash(*r.OperationRequest), generation: r.Configuration.Generation, leaseHash: captureHash(lease), registryHash: captureHash(registry), bindingHash: captureHash(birth)}
	docs := []store.Doc{
		{Kind: "host_capture_registry", ID: hostCaptureRegistryID, Expected: &rr, ReadOnly: true},
		{Kind: "binding", ID: birthID, Workspace: r.WorkspaceID, Expected: &br, ReadOnly: true},
	}
	return admission, docs, nil
}

func (n *Netplane) validateHostCaptureAddAdmissionLocked(ctx context.Context, l *listener, r hostCaptureRecord, lease hostCaptureLease) error {
	b := n.hostCaptureBridges[r.ID]
	if b.addServing == nil {
		return errors.New("HOST_CAPTURE_ADD_SERVING_NOT_ADMITTED")
	}
	if err := validateHostCaptureAddWriter(r, lease); err != nil {
		return err
	}
	_, _, err := n.hostCaptureAddAnchorsLocked(ctx, l, r, lease)
	if err != nil {
		return err
	}
	return nil
}

func (n *Netplane) revokeHostCaptureAddServing(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if b := n.hostCaptureBridges[id]; b != nil {
		b.addServing = nil
	}
}
