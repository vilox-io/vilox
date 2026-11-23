package devicestream

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"strings"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type Manager struct {
	db       *store.Store
	carriers map[string]Carrier
	resolve  Resolver
	studio   string
	owner    OwnerObserver
	locks    sync.Map
	mu       sync.Mutex
	live     map[string]*relay
	closing  bool
	opens    sync.WaitGroup
	life     context.Context
	stop     context.CancelFunc
}

func New(db *store.Store, carriers map[string]Carrier, resolve Resolver, studio string, owner OwnerObserver) (*Manager, error) {
	if db == nil || resolve == nil || studio == "" {
		return nil, Reject("DEVICE_STREAM_OWNER_REQUIRED")
	}
	if err := db.EnsureDeviceRoutePortIndex(context.Background()); err != nil {
		return nil, err
	}
	life, stop := context.WithCancel(context.Background())
	return &Manager{db: db, carriers: carriers, resolve: resolve, studio: studio, owner: owner, live: map[string]*relay{}, life: life, stop: stop}, nil
}

func (m *Manager) lock(ctx context.Context, id string) (func(), error) {
	v, _ := m.locks.LoadOrStore(id, make(chan struct{}, 1))
	lane := v.(chan struct{})
	select {
	case lane <- struct{}{}:
		return func() { <-lane }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func requestHash(request Request) string {
	b, _ := json.Marshal(request)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func validRequest(r Request) bool {
	for _, s := range []string{r.StreamID, r.DeviceID, r.PluginID, r.PluginVersion, r.BridgeID, r.AppID, r.HoldID} {
		if s == "" || strings.ContainsAny(s, "\x00\r\n") {
			return false
		}
	}
	return true
}

func sameDevice(r Record, d contracts.Device) bool {
	return d.DeviceID == r.DeviceID && d.Platform == r.Platform && d.Kind == r.RuntimeKind &&
		d.PlatformIdentityRef == r.PlatformIdentityRef && d.DebugTarget == r.DebugTarget &&
		d.BootIdentity == r.BootIdentity && d.ConnectionGeneration == r.ConnectionGeneration && d.Epoch == r.Epoch && d.SessionID == r.NativeSessionID
}

func deviceGuard(r Record) store.Doc {
	// Presence and diagnostic refreshes do not replace the admitted carrier.
	// Check its binding and owner in the publication transaction instead.
	return store.Doc{Kind: "device", ID: r.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var current contracts.Device
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if !sameDevice(r, current) || current.Fenced || current.HoldID != r.HoldID {
			return store.ErrConflict
		}
		return nil
	}}
}

func closureOwner(r Record) (string, string) {
	if r.AttemptID != "" {
		return "attempt", r.AttemptID
	}
	return r.OwnerKind, r.OwnerID
}

func (m *Manager) holdGuard(ctx context.Context, workspace string, q Request, d contracts.Device, frozen *Record) (contracts.Hold, []store.Doc, error) {
	var h contracts.Hold
	hr, err := m.db.GetInWorkspace(ctx, "hold", q.HoldID, workspace, &h)
	if err != nil {
		return h, nil, err
	}
	if h.HoldID != q.HoldID || h.WorkspaceID != workspace || h.DeviceID != d.DeviceID || h.State != "active" ||
		d.HoldID != h.HoldID || h.Epoch != d.Epoch || h.SessionID != d.SessionID || h.OwnerID == "" ||
		(h.OwnerKind != "manual" && h.OwnerKind != "run") || h.OwnerKind == "manual" && q.AttemptID != "" {
		return h, nil, Reject("DEVICE_STREAM_HOLD_OWNER_MISMATCH")
	}
	if frozen != nil && (h.OwnerKind != frozen.OwnerKind || h.OwnerID != frozen.OwnerID || h.Epoch != frozen.Epoch || h.SessionID != frozen.NativeSessionID) {
		return h, nil, Reject("DEVICE_STREAM_HOLD_GENERATION_CHANGED")
	}
	docs := []store.Doc{{Kind: "hold", ID: h.HoldID, Workspace: workspace, ReadOnly: true, Expected: &hr}}
	if h.OwnerKind == "run" {
		var run contracts.Run
		rr, err := m.db.GetInWorkspace(ctx, "run", h.OwnerID, workspace, &run)
		if err != nil {
			return h, nil, err
		}
		if run.RunID != h.OwnerID || run.WorkspaceID != workspace || run.SealedAt != "" || run.CancelRequested {
			return h, nil, Reject("DEVICE_STREAM_RUN_OWNER_MISMATCH")
		}
		docs = append(docs, store.Doc{Kind: "run", ID: run.RunID, Workspace: workspace, ReadOnly: true, Expected: &rr})
	}
	if q.AttemptID != "" {
		var a contracts.Attempt
		ar, err := m.db.GetInWorkspace(ctx, "attempt", q.AttemptID, workspace, &a)
		if err != nil {
			return h, nil, err
		}
		if a.AttemptID != q.AttemptID || a.RunID != h.OwnerID || a.DeviceID != d.DeviceID || a.HoldID != h.HoldID ||
			a.EpochAtStart != h.Epoch || a.SealedAt != "" {
			return h, nil, Reject("DEVICE_STREAM_ATTEMPT_OWNER_MISMATCH")
		}
		docs = append(docs, store.Doc{Kind: "attempt", ID: a.AttemptID, Workspace: workspace, ReadOnly: true, Expected: &ar})
		if a.SessionIDAtStart != d.SessionID {
			head, successorErr := m.db.NativeSessionSuccessor(ctx, workspace, d.DeviceID, a.AttemptID, a.SessionIDAtStart, d.SessionID)
			if successorErr != nil {
				return h, nil, errors.Join(Reject("DEVICE_STREAM_TRANSPORT_SUCCESSOR_UNPROVEN"), successorErr)
			}
			var current store.NativeSessionSuccessorHead
			headRevision, successorErr := m.db.GetInWorkspace(ctx, "native_session_successor", store.NativeSessionSuccessorHeadID(d.DeviceID, a.AttemptID), workspace, &current)
			if successorErr != nil || !reflect.DeepEqual(current, head) {
				return h, nil, errors.Join(successorErr, Reject("DEVICE_STREAM_TRANSPORT_SUCCESSOR_CHANGED"))
			}
			docs = append(docs, store.Doc{Kind: "native_session_successor", ID: store.NativeSessionSuccessorHeadID(d.DeviceID, a.AttemptID), Workspace: workspace, ReadOnly: true, Expected: &headRevision})
		}
	}
	return h, docs, nil
}

func loopbackAddress() (string, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	address := l.Addr().String()
	return address, l.Close()
}

// Open returns the original record on a repeated ID. It never reconnects an
// uncertain stream, even when a later caller supplies a fresh context.
func (m *Manager) Open(ctx context.Context, workspace string, request Request) (Record, error) {
	if workspace == "" || !validRequest(request) {
		return Record{}, Reject("DEVICE_STREAM_REQUEST_INVALID")
	}
	unlock, err := m.lock(ctx, request.StreamID)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	var old Record
	if _, err := m.db.Get(ctx, "device_stream", request.StreamID, &old); err == nil {
		if old.WorkspaceID != workspace {
			return Record{}, Reject("DEVICE_STREAM_OWNER_MISMATCH")
		}
		if old.PayloadHash != requestHash(request) {
			return old, Reject("DEVICE_STREAM_ID_PAYLOAD_MISMATCH")
		}
		return old, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return Record{}, err
	}
	m.mu.Lock()
	closing := m.closing
	if !closing {
		m.opens.Add(1)
	}
	m.mu.Unlock()
	if closing {
		return Record{}, Reject("DEVICE_STREAM_OWNER_CLOSING")
	}
	defer m.opens.Done()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(m.life, cancel)
	defer stop()
	defer cancel()
	if err := m.db.DispatchError(); err != nil {
		return Record{}, err
	}
	var ws contracts.Workspace
	wr, err := m.db.Get(ctx, "workspace", workspace, &ws)
	if err != nil {
		return Record{}, err
	}
	var d contracts.Device
	_, err = m.db.Get(ctx, "device", request.DeviceID, &d)
	if err != nil {
		return Record{}, err
	}
	if d.DeviceID != request.DeviceID || d.PlatformIdentityRef == "" || d.DebugTarget == "" || d.ConnectionGeneration == "" {
		return Record{}, Reject("DEVICE_STREAM_DEVICE_BINDING_REQUIRED")
	}
	if d.Fenced {
		return Record{}, Reject("DEVICE_STREAM_DEVICE_FENCED")
	}
	hold, guards, err := m.holdGuard(ctx, workspace, request, d, nil)
	if err != nil {
		return Record{}, err
	}
	declaration, err := m.resolve(ctx, workspace, request.PluginID, request.PluginVersion, request.BridgeID)
	if err != nil {
		return Record{}, err
	}
	digest, err := hex.DecodeString(declaration.ManifestSHA256)
	if err != nil || len(digest) != sha256.Size || declaration.DevicePort < 1 || declaration.DevicePort > 65535 {
		return Record{}, Reject("DEVICE_STREAM_DECLARATION_INVALID")
	}
	carrier := m.carriers[d.Platform]
	if carrier == nil {
		return Record{}, Reject("DEVICE_STREAM_PLATFORM_UNSUPPORTED")
	}
	address, err := loopbackAddress()
	if err != nil {
		return Record{}, err
	}
	plan, err := carrier.Plan(ctx, d, declaration.DevicePort, address)
	if err != nil {
		return Record{}, err
	}
	if plan.Kind != "socket" && plan.Kind != "forward" && plan.Kind != "shared-host" || plan.Kind == "shared-host" && d.Kind != "simulator" {
		return Record{}, Reject("DEVICE_STREAM_PLAN_INVALID")
	}
	var hostOwner *HostOwner
	if m.owner != nil {
		observed, err := m.owner.Current(ctx)
		if err != nil {
			return Record{}, err
		}
		hostOwner = &observed
	}
	now := store.Now()
	r := Record{Request: request, WorkspaceID: workspace, Platform: d.Platform, RuntimeKind: d.Kind,
		PlatformIdentityRef: d.PlatformIdentityRef, DebugTarget: d.DebugTarget, BootIdentity: d.BootIdentity,
		ConnectionGeneration: d.ConnectionGeneration, DevicePort: declaration.DevicePort, ManifestSHA256: declaration.ManifestSHA256,
		Epoch: d.Epoch, NativeSessionID: d.SessionID, OwnerKind: hold.OwnerKind, OwnerID: hold.OwnerID,
		HostAddress: address, Kind: plan.Kind, Metadata: plan.Metadata, State: "planned", Operation: "create",
		ResourceID: request.StreamID + ":device_stream", StudioInstance: m.studio, HostOwner: hostOwner, PayloadHash: requestHash(request), CreatedAt: now, UpdatedAt: now}
	scope, owner := closureOwner(r)
	closure := contracts.ResourceClosure{ResourceID: r.ResourceID, Kind: "device_stream", OwnerScope: scope, OwnerID: owner,
		DeviceID: r.DeviceID, Critical: true, RequiredForVerdict: true, Status: "pending", Metadata: map[string]any{"streamId": r.StreamID, "holdId": r.HoldID}}
	guards = append(guards, []store.Doc{
		{Kind: "workspace", ID: workspace, Workspace: workspace, ReadOnly: true, Expected: &wr},
		deviceGuard(r),
		{Kind: "device_stream", ID: r.StreamID, Workspace: workspace, Value: r, CreateOnly: true},
		{Kind: "closure", ID: r.ResourceID, Workspace: workspace, Value: closure, CreateOnly: true},
	}...)
	if err := m.db.Batch(ctx, guards, "device.stream_planned", r.StreamID, nil); err != nil {
		if errors.Is(err, store.ErrConflict) {
			// The admission transaction rolled back; no carrier was opened and
			// no stream identity exists for the caller to retire.
			return Record{}, err
		}
		return r, store.DeviceRoutePortError(err)
	}
	if err := ctx.Err(); err != nil {
		r.State, r.ErrorCode, r.ProofRef = "closed", "DEVICE_STREAM_NOT_DISPATCHED", Proof("stream-not-dispatched", r)
		return r, errors.Join(err, m.save(r, "closed", ""))
	}
	conn, proof, err := carrier.Open(ctx, r)
	if err != nil {
		if conn != nil {
			_ = conn.Close()
		}
		if BeforeEffect(err) {
			r.State, r.ErrorCode, r.ProofRef = "closed", "DEVICE_STREAM_NOT_DISPATCHED", Proof("stream-not-dispatched", r)
			return r, errors.Join(err, m.save(r, "closed", ""))
		}
		var failure *Error
		if errors.As(err, &failure) && failure.ClosedProof != "" {
			r.State, r.ErrorCode, r.ProofRef = "closed", failure.Code, failure.ClosedProof
			return r, errors.Join(err, m.save(r, "closed", ""))
		}
		r.State, r.ErrorCode = "unresolved", "DEVICE_STREAM_CREATE_UNCONFIRMED"
		return r, errors.Join(err, m.save(r, "unresolved", "carrier create or receipt unconfirmed"))
	}
	if proof == "" || r.Kind == "forward" && conn != nil || r.Kind != "forward" && conn == nil {
		if conn != nil {
			_ = conn.Close()
		}
		r.State, r.ErrorCode = "unresolved", "DEVICE_STREAM_CREATE_UNCONFIRMED"
		return r, errors.Join(errors.New("DEVICE_STREAM_CARRIER_RECEIPT_INVALID"), m.save(r, "unresolved", "carrier receipt missing or inconsistent"))
	}
	var live *relay
	if conn != nil {
		live, err = newRelay(r.HostAddress, conn)
		if err != nil {
			closeErr := conn.Close()
			r.State, r.ErrorCode, r.ProofRef = "closed", "DEVICE_STREAM_LISTENER_UNAVAILABLE", Proof("owned-stream-sockets-closed", r)
			if closeErr != nil {
				r.State, r.ProofRef = "unresolved", ""
			}
			return r, errors.Join(err, closeErr, m.save(r, r.State, "listener did not open"))
		}
	}
	m.mu.Lock()
	m.live[r.StreamID] = live
	closing = m.closing
	m.mu.Unlock()
	r.State, r.ProofRef = "ready", proof
	if r.Kind == "shared-host" {
		r.State = "unpaired"
	}
	if err := carrier.Verify(ctx, r); err != nil {
		r.State, r.ErrorCode = "unresolved", "DEVICE_STREAM_CREATE_UNCONFIRMED"
		return r, errors.Join(err, m.save(r, "unresolved", "carrier changed before publication"))
	}
	if closing || ctx.Err() != nil {
		r.State, r.ErrorCode = "unresolved", "DEVICE_STREAM_CREATE_UNCONFIRMED"
		return r, errors.Join(ctx.Err(), errors.New(r.ErrorCode), m.save(r, "unresolved", "owner closing or caller cancelled before publication"))
	}
	if err := m.save(r, "pending", ""); err != nil {
		r.State, r.ErrorCode = "unresolved", "DEVICE_STREAM_READY_NOT_PUBLISHED"
		return r, err
	}
	return r, nil
}

func (m *Manager) load(ctx context.Context, workspace, id string) (Record, contracts.ResourceClosure, int64, int64, error) {
	var r Record
	var c contracts.ResourceClosure
	rr, err := m.db.GetInWorkspace(ctx, "device_stream", id, workspace, &r)
	if err != nil {
		return r, c, 0, 0, err
	}
	cr, err := m.db.GetInWorkspace(ctx, "closure", r.ResourceID, workspace, &c)
	scope, owner := closureOwner(r)
	if err != nil || c.ResourceID != r.ResourceID || c.Kind != "device_stream" || c.OwnerID != owner || c.OwnerScope != scope || c.DeviceID != r.DeviceID {
		return r, c, 0, 0, errors.New("DEVICE_STREAM_RESOURCE_OWNER_MISMATCH")
	}
	return r, c, rr, cr, nil
}

func (m *Manager) save(r Record, status, reason string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	old, c, rr, cr, err := m.load(ctx, r.WorkspaceID, r.StreamID)
	if err != nil {
		return err
	}
	if old.PayloadHash != r.PayloadHash || old.ResourceID != r.ResourceID || old.StudioInstance != r.StudioInstance || old.State == "closed" && r.State != "closed" {
		return errors.New("DEVICE_STREAM_RECEIPT_OWNER_CHANGED")
	}
	docs := []store.Doc{}
	if r.State == "ready" || r.State == "unpaired" {
		var d contracts.Device
		_, err := m.db.Get(ctx, "device", r.DeviceID, &d)
		if err != nil || !sameDevice(r, d) || d.Fenced {
			return errors.New("DEVICE_STREAM_DEVICE_CHANGED")
		}
		_, guards, err := m.holdGuard(ctx, r.WorkspaceID, r.Request, d, &r)
		if err != nil {
			return err
		}
		docs = append(docs, guards...)
		docs = append(docs, deviceGuard(r))
	}
	c.Status, c.Reason, c.ProofRef = status, reason, r.ProofRef
	r.UpdatedAt = store.Now()
	docs = append(docs, store.Doc{Kind: "device_stream", ID: r.StreamID, Workspace: r.WorkspaceID, Value: r, Expected: &rr},
		store.Doc{Kind: "closure", ID: r.ResourceID, Workspace: r.WorkspaceID, Value: c, Expected: &cr})
	return m.db.Batch(ctx, docs, "device.stream_updated", r.StreamID, map[string]any{"state": r.State, "operation": r.Operation})
}

func (m *Manager) Get(ctx context.Context, workspace, id string) (Record, error) {
	r, c, _, _, err := m.load(ctx, workspace, id)
	if err == nil && r.State == "closed" && (c.Status != "closed" || c.ProofRef == "" || c.ProofRef != r.ProofRef) {
		err = errors.New("DEVICE_STREAM_CLOSURE_UNCONFIRMED")
	}
	return r, err
}

func (m *Manager) List(ctx context.Context, workspace string) ([]Record, error) {
	rows, err := m.db.List(ctx, "device_stream", workspace)
	if err != nil {
		return nil, err
	}
	result := []Record{}
	for _, raw := range rows {
		var r Record
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, nil
}

func (m *Manager) Verify(ctx context.Context, workspace, id string) (Record, error) {
	r, err := m.Get(ctx, workspace, id)
	if err != nil {
		return r, err
	}
	if r.State == "unpaired" {
		return r, Reject("DEVICE_STREAM_UNPAIRED")
	}
	if r.State != "ready" || r.Operation != "create" || r.StudioInstance != m.studio {
		return r, Reject("DEVICE_STREAM_NOT_READY")
	}
	var d contracts.Device
	if _, err := m.db.Get(ctx, "device", r.DeviceID, &d); err != nil {
		return r, err
	}
	if !sameDevice(r, d) || d.Fenced {
		return r, Reject("DEVICE_STREAM_DEVICE_CHANGED")
	}
	if _, _, err := m.holdGuard(ctx, workspace, r.Request, d, &r); err != nil {
		return r, err
	}
	m.mu.Lock()
	live, owned := m.live[id]
	m.mu.Unlock()
	if !owned || live != nil && live.closed() {
		return r, Reject("DEVICE_STREAM_CONNECTION_CLOSED")
	}
	return r, m.carriers[r.Platform].Verify(ctx, r)
}

// Pair is an internal Authority port. It records a real handshake receipt; it
// cannot create one and cannot infer a native identity from an SDK identifier.
func (m *Manager) Pair(ctx context.Context, workspace, id string, proof PairingProof) (Record, error) {
	unlock, err := m.lock(ctx, id)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	r, err := m.Get(ctx, workspace, id)
	if err != nil {
		return r, err
	}
	if r.State != "unpaired" || r.Kind != "shared-host" || r.StudioInstance != m.studio ||
		proof.PlatformIdentityRef != r.PlatformIdentityRef || proof.ConnectionGeneration != r.ConnectionGeneration || proof.AppID != r.AppID ||
		proof.HoldID != r.HoldID || proof.Epoch != r.Epoch || proof.NativeSessionID != r.NativeSessionID || proof.SDKIdentity == "" || proof.ProofRef == "" {
		return r, Reject("DEVICE_STREAM_PAIRING_PROOF_REQUIRED")
	}
	if err := m.carriers[r.Platform].Verify(ctx, r); err != nil {
		return r, err
	}
	r.Pairing, r.State = &proof, "ready"
	return r, m.save(r, "pending", "")
}

func (m *Manager) Close(ctx context.Context, workspace, id string) (Record, error) {
	unlock, err := m.lock(ctx, id)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	r, err := m.Get(ctx, workspace, id)
	if err != nil || r.State == "closed" {
		return r, err
	}
	carrier := m.carriers[r.Platform]
	if carrier == nil {
		return r, Reject("DEVICE_STREAM_PLATFORM_UNSUPPORTED")
	}
	var proof string
	m.mu.Lock()
	live, owned := m.live[id]
	m.mu.Unlock()
	readonly := r.StudioInstance != m.studio || r.Operation == "close"
	if readonly {
		if r.StudioInstance == m.studio && r.Kind != "forward" && owned && live != nil && live.cleanlyClosed() {
			proof = Proof("owned-stream-sockets-closed", r)
		} else if r.Kind != "forward" {
			if r.HostOwner == nil || m.owner == nil {
				err = errors.New("DEVICE_STREAM_ORIGINAL_SOCKET_OWNER_UNCONFIRMED")
			} else {
				proof, err = m.owner.ConfirmRetired(ctx, *r.HostOwner)
				if err == nil && proof != "" {
					proof = Proof("socket-owner-retired:"+proof, r)
				}
			}
		} else {
			proof, err = carrier.ConfirmAbsent(ctx, r)
		}
	} else {
		// Persist close admission before any carrier remove. An uncertain remove
		// is thereafter reconciled only by an absence inventory.
		if r.Kind == "forward" && r.State != "ready" {
			err = carrier.Verify(ctx, r)
			if err != nil {
				proof, err = carrier.ConfirmAbsent(ctx, r)
				readonly = true
			}
		}
		if !readonly && err == nil {
			if err := ctx.Err(); err != nil {
				return r, err
			}
			r.Operation, r.State, r.ErrorCode = "close", "unresolved", "DEVICE_STREAM_CLOSE_UNCONFIRMED"
			if err := m.save(r, "unresolved", "close admitted; carrier outcome pending"); err != nil {
				return r, err
			}
			if r.Kind == "forward" {
				proof, err = carrier.Close(ctx, r)
			} else if owned && live != nil {
				err = live.close()
				if err == nil {
					proof = Proof("owned-stream-sockets-closed", r)
				}
			} else {
				err = errors.New("DEVICE_STREAM_LOCAL_OWNER_UNCONFIRMED")
			}
		}
	}
	if err != nil || proof == "" {
		r.State, r.ErrorCode = "unresolved", "DEVICE_STREAM_CLOSE_UNCONFIRMED"
		if BeforeEffect(err) && !readonly {
			r.Operation, r.ErrorCode = "create", "DEVICE_STREAM_CLOSE_NOT_DISPATCHED"
		}
		return r, errors.Join(err, errors.New(r.ErrorCode), m.save(r, "unresolved", "exact resource closure unconfirmed"))
	}
	r.State, r.Operation, r.ProofRef, r.ErrorCode = "closed", "close", proof, ""
	err = m.save(r, "closed", "")
	if err == nil {
		m.mu.Lock()
		delete(m.live, id)
		m.mu.Unlock()
	}
	return r, err
}

// Recovery never dispatches a new open or remove for an interrupted owner.
func (m *Manager) Recover(ctx context.Context) error {
	rows, err := m.List(ctx, "")
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.State == "closed" || r.StudioInstance == m.studio {
			continue
		}
		r.State, r.ErrorCode = "unresolved", "DEVICE_STREAM_HOST_INTERRUPTED"
		if err := m.save(r, "unresolved", "original Engine owner interrupted; read-only reconciliation required"); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) CloseOwned(ctx context.Context) error {
	m.mu.Lock()
	m.closing = true
	m.stop()
	m.mu.Unlock()
	drained := make(chan struct{})
	go func() { m.opens.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-ctx.Done():
		return ctx.Err()
	}
	rows, err := m.List(ctx, "")
	if err != nil {
		return err
	}
	var failures []error
	for _, r := range rows {
		if r.State != "closed" && r.StudioInstance == m.studio {
			if _, err := m.Close(ctx, r.WorkspaceID, r.StreamID); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}
