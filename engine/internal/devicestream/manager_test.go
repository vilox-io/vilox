package devicestream_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/store"
)

type fixtureCarrier struct {
	kind                 string
	address              string
	opens, closes, reads atomic.Int32
	active               atomic.Bool
	openErr, closeErr    error
	onOpen               func(devicestream.Record)
	onPlan               func()
	waitForCancel        chan struct{}
	wrap                 func(net.Conn) net.Conn
}

func (c *fixtureCarrier) Plan(context.Context, contracts.Device, int, string) (devicestream.Plan, error) {
	if c.onPlan != nil {
		c.onPlan()
	}
	return devicestream.Plan{Kind: c.kind, Metadata: map[string]string{"fixture": "exact-selected-device"}}, nil
}
func (c *fixtureCarrier) Open(ctx context.Context, r devicestream.Record) (net.Conn, string, error) {
	c.opens.Add(1)
	if c.waitForCancel != nil {
		close(c.waitForCancel)
		<-ctx.Done()
		return nil, "", ctx.Err()
	}
	if c.onOpen != nil {
		c.onOpen(r)
	}
	if c.openErr != nil {
		return nil, "", c.openErr
	}
	if c.kind == "forward" {
		c.active.Store(true)
		return nil, devicestream.Proof("fixture-forward", r), nil
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", c.address)
	if err == nil && c.wrap != nil {
		conn = c.wrap(conn)
	}
	return conn, devicestream.Proof("fixture-stream", r), err
}
func (c *fixtureCarrier) Verify(context.Context, devicestream.Record) error {
	c.reads.Add(1)
	if c.kind == "forward" && !c.active.Load() {
		return errors.New("FIXTURE_FORWARD_ABSENT")
	}
	return nil
}
func (c *fixtureCarrier) Close(_ context.Context, r devicestream.Record) (string, error) {
	c.closes.Add(1)
	if c.closeErr != nil {
		return "", c.closeErr
	}
	c.active.Store(false)
	return devicestream.Proof("fixture-forward-absent", r), nil
}
func (c *fixtureCarrier) ConfirmAbsent(_ context.Context, r devicestream.Record) (string, error) {
	c.reads.Add(1)
	if c.active.Load() {
		return "", errors.New("FIXTURE_FORWARD_STILL_PRESENT")
	}
	return devicestream.Proof("fixture-forward-absent-readonly", r), nil
}

func echo(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return l.Addr().String()
}

func fixture(t *testing.T, kind string) (*devicestream.Manager, *store.Store, *fixtureCarrier, devicestream.Resolver, devicestream.Request) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	d := contracts.Device{DeviceID: "selected", Platform: "android", Kind: "physical", PlatformIdentityRef: "android:serial-selected",
		DebugTarget: "selected-carrier", BootIdentity: "boot", ConnectionGeneration: "connection-1", Epoch: "epoch-1", SessionID: "native-session", HoldID: "owned-hold"}
	if kind == "shared-host" {
		d.Kind = "simulator"
	}
	for _, w := range []string{"workspace", "neighbor"} {
		if err := db.Put(context.Background(), "workspace", w, w, contracts.Workspace{WorkspaceID: w}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(context.Background(), "hold", d.HoldID, "workspace", contracts.Hold{HoldID: d.HoldID, DeviceID: d.DeviceID, WorkspaceID: "workspace",
		OwnerKind: "manual", OwnerID: "manual-owner", State: "active", Epoch: d.Epoch, SessionID: d.SessionID}); err != nil {
		t.Fatal(err)
	}
	c := &fixtureCarrier{kind: kind, address: echo(t)}
	resolve := devicestream.Resolver(func(_ context.Context, ws, plugin, version, bridge string) (devicestream.Declaration, error) {
		if ws != "workspace" || plugin != "extension" || version != "1" || bridge != "sdk" {
			return devicestream.Declaration{}, errors.New("FIXTURE_DECLARATION_NOT_INSTALLED")
		}
		return devicestream.Declaration{DevicePort: 19820, ManifestSHA256: strings.Repeat("a", 64)}, nil
	})
	m, err := devicestream.New(db, map[string]devicestream.Carrier{"android": c}, resolve, "engine-owner", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.CloseOwned(context.Background()) })
	return m, db, c, resolve, devicestream.Request{StreamID: "stream", DeviceID: d.DeviceID, PluginID: "extension", PluginVersion: "1", BridgeID: "sdk", AppID: "example.app", HoldID: d.HoldID}
}

func closure(t *testing.T, db *store.Store, r devicestream.Record) contracts.ResourceClosure {
	t.Helper()
	var c contracts.ResourceClosure
	if _, err := db.Get(context.Background(), "closure", r.ResourceID, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRealLoopbackCarriesExactFramedBytesAndClosesItsOnlyConnection(t *testing.T) {
	m, db, c, _, q := fixture(t, "socket")
	c.onOpen = func(r devicestream.Record) {
		persisted, err := m.Get(context.Background(), "workspace", r.StreamID)
		if err != nil || persisted.State != "planned" || closure(t, db, r).Status != "pending" {
			t.Fatal("carrier dispatched without durable owner", persisted, err)
		}
	}
	r, err := m.Open(context.Background(), "workspace", q)
	if err != nil || r.State != "ready" || r.DevicePort != 19820 {
		t.Fatal(r, err)
	}
	if _, err := m.Verify(context.Background(), "workspace", q.StreamID); err != nil {
		t.Fatal(err)
	}
	peer, err := net.Dial("tcp4", r.HostAddress)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(3 * time.Second))
	want := append([]byte{0, 0, 0, 7}, []byte("中\x00\xff🙂")...)
	if _, err := peer.Write(want); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(peer, got); err != nil || !bytes.Equal(got, want) {
		t.Fatal("stream changed protocol bytes", got, err)
	}
	if _, err := m.Open(context.Background(), "workspace", q); err != nil || c.opens.Load() != 1 {
		t.Fatal("same ID opened SDK twice", c.opens.Load(), err)
	}
	r, err = m.Close(context.Background(), "workspace", r.StreamID)
	if err != nil || r.State != "closed" || closure(t, db, r).Status != "closed" {
		t.Fatal(r, err)
	}
	if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatal("owned sockets still open", err)
	}
	if c.closes.Load() != 0 {
		t.Fatal("socket owner called a carrier remove", c.closes.Load())
	}
}

func TestStableIDRejectsDifferentPayloadAndWorkspaceWithoutReopening(t *testing.T) {
	m, _, c, _, q := fixture(t, "socket")
	if _, err := m.Open(context.Background(), "workspace", q); err != nil {
		t.Fatal(err)
	}
	q.AppID = "different.app"
	if _, err := m.Open(context.Background(), "workspace", q); err == nil || err.Error() != "DEVICE_STREAM_ID_PAYLOAD_MISMATCH" {
		t.Fatal(err)
	}
	if _, err := m.Open(context.Background(), "neighbor", q); err == nil || err.Error() != "DEVICE_STREAM_OWNER_MISMATCH" {
		t.Fatal(err)
	}
	if c.opens.Load() != 1 {
		t.Fatal(c.opens.Load())
	}
}

func TestUnknownCreateAndCloseRetainOriginalIDAndNeverReplayMutations(t *testing.T) {
	m, db, c, _, q := fixture(t, "forward")
	c.openErr = errors.New("carrier response lost")
	c.onOpen = func(devicestream.Record) { c.active.Store(true) }
	r, err := m.Open(context.Background(), "workspace", q)
	if err == nil || r.State != "unresolved" || r.Operation != "create" || closure(t, db, r).Status != "unresolved" {
		t.Fatal(r, err)
	}
	if _, err := m.Open(context.Background(), "workspace", q); err != nil || c.opens.Load() != 1 {
		t.Fatal("unknown create replayed", c.opens.Load(), err)
	}
	c.closeErr = errors.New("remove response lost")
	r, err = m.Close(context.Background(), "workspace", r.StreamID)
	if err == nil || r.Operation != "close" || c.closes.Load() != 1 {
		t.Fatal(r, err)
	}
	if _, err = m.Close(context.Background(), "workspace", r.StreamID); err == nil || c.closes.Load() != 1 {
		t.Fatal("unknown remove replayed", err, c.closes.Load())
	}
	c.active.Store(false)
	r, err = m.Close(context.Background(), "workspace", r.StreamID)
	if err != nil || r.State != "closed" || c.closes.Load() != 1 || c.opens.Load() != 1 {
		t.Fatal(r, err)
	}
}

func TestKnownPreEffectRefusalClosesDurableIntent(t *testing.T) {
	m, db, c, _, q := fixture(t, "forward")
	c.openErr = devicestream.Reject("fixture-pre-effect-refusal")
	r, err := m.Open(context.Background(), "workspace", q)
	if err == nil || r.State != "closed" || r.ProofRef == "" || closure(t, db, r).Status != "closed" || c.active.Load() {
		t.Fatal(r, err)
	}
}

func TestCancellationAfterDispatchRemainsUnknownAndNoRepeatedOpen(t *testing.T) {
	m, _, c, _, q := fixture(t, "forward")
	ctx, cancel := context.WithCancel(context.Background())
	c.onOpen = func(devicestream.Record) { c.active.Store(true); cancel() }
	c.openErr = context.Canceled
	r, err := m.Open(ctx, "workspace", q)
	if err == nil || r.State != "unresolved" || r.Operation != "create" {
		t.Fatal(r, err)
	}
	if _, err := m.Open(context.Background(), "workspace", q); err != nil || c.opens.Load() != 1 {
		t.Fatal("cancelled open replayed", err, c.opens.Load())
	}
}

func TestRecoveryOnlyReadsOriginalCarrierAndDoesNotStealItsClose(t *testing.T) {
	m, db, c, resolve, q := fixture(t, "forward")
	r, err := m.Open(context.Background(), "workspace", q)
	if err != nil {
		t.Fatal(err)
	}
	later, err := devicestream.New(db, map[string]devicestream.Carrier{"android": c}, resolve, "later-engine", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := later.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	r, err = later.Open(context.Background(), "workspace", q)
	if err != nil || r.State != "unresolved" || c.opens.Load() != 1 {
		t.Fatal(r, err)
	}
	if _, err := later.Close(context.Background(), "workspace", q.StreamID); err == nil || c.closes.Load() != 0 {
		t.Fatal("new owner removed original carrier", err, c.closes.Load())
	}
	c.active.Store(false)
	r, err = later.Close(context.Background(), "workspace", q.StreamID)
	if err != nil || r.State != "closed" || c.closes.Load() != 0 {
		t.Fatal(r, err)
	}
}

func TestGenerationChangeAndExistingFenceBlockUse(t *testing.T) {
	m, db, c, _, q := fixture(t, "socket")
	r, err := m.Open(context.Background(), "workspace", q)
	if err != nil {
		t.Fatal(err)
	}
	d := devicestream.Device(r)
	d.ConnectionGeneration = "replacement-generation"
	if err := db.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Verify(context.Background(), "workspace", r.StreamID); err == nil || err.Error() != "DEVICE_STREAM_DEVICE_CHANGED" {
		t.Fatal(err)
	}
	d.Fenced = true
	if err := db.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	q.StreamID = "new-stream"
	if _, err := m.Open(context.Background(), "workspace", q); err == nil || err.Error() != "DEVICE_STREAM_DEVICE_FENCED" || c.opens.Load() != 1 {
		t.Fatal("new stream bypassed old fence", err, c.opens.Load())
	}
}

func TestSharedHostRemainsUnpairedUntilExplicitMatchingHandshakeProof(t *testing.T) {
	m, _, _, _, q := fixture(t, "shared-host")
	r, err := m.Open(context.Background(), "workspace", q)
	if err != nil || r.State != "unpaired" {
		t.Fatal(r, err)
	}
	if _, err := m.Verify(context.Background(), "workspace", r.StreamID); err == nil || err.Error() != "DEVICE_STREAM_UNPAIRED" {
		t.Fatal("shared port implied device pairing", err)
	}
	proof := devicestream.PairingProof{PlatformIdentityRef: "android:other-device", ConnectionGeneration: r.ConnectionGeneration, AppID: r.AppID,
		HoldID: r.HoldID, Epoch: r.Epoch, NativeSessionID: r.NativeSessionID, SDKIdentity: "opaque-sdk-id-not-native-udid", ProofRef: "actual-handshake-receipt"}
	if _, err := m.Pair(context.Background(), "workspace", r.StreamID, proof); err == nil {
		t.Fatal("foreign device pairing accepted")
	}
	proof.PlatformIdentityRef = r.PlatformIdentityRef
	r, err = m.Pair(context.Background(), "workspace", r.StreamID, proof)
	if err != nil || r.State != "ready" || r.PlatformIdentityRef == proof.SDKIdentity || r.Pairing.SDKIdentity != proof.SDKIdentity {
		t.Fatal(r, err)
	}
	if _, err := m.Verify(context.Background(), "workspace", r.StreamID); err != nil {
		t.Fatal(err)
	}
}

func TestEngineClosureClosesPendingAcceptAndRejectsNewResources(t *testing.T) {
	m, db, _, _, q := fixture(t, "socket")
	r, err := m.Open(context.Background(), "workspace", q)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CloseOwned(context.Background()); err != nil || closure(t, db, r).Status != "closed" {
		t.Fatal(err)
	}
	if conn, err := net.DialTimeout("tcp4", r.HostAddress, time.Second); err == nil {
		conn.Close()
		t.Fatal("shutdown left its listener open")
	}
	q.StreamID = "after-shutdown"
	if _, err := m.Open(context.Background(), "workspace", q); err == nil || err.Error() != "DEVICE_STREAM_OWNER_CLOSING" {
		t.Fatal(err)
	}
}

func TestOwnedHoldIsRequiredAndWrongOwnerOrGenerationCannotOpen(t *testing.T) {
	for _, mode := range []string{"missing-hold", "wrong-device-holder", "released", "wrong-workspace", "wrong-epoch", "wrong-native-session", "management-owner", "missing-owner", "manual-attempt"} {
		t.Run(mode, func(t *testing.T) {
			m, db, c, _, q := fixture(t, "socket")
			var h contracts.Hold
			var d contracts.Device
			if _, err := db.Get(context.Background(), "hold", q.HoldID, &h); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Get(context.Background(), "device", q.DeviceID, &d); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "missing-hold":
				q.HoldID = ""
			case "wrong-device-holder":
				d.HoldID = "neighbor-hold"
			case "released":
				h.State = "released"
			case "wrong-workspace":
				h.WorkspaceID = "neighbor"
			case "wrong-epoch":
				h.Epoch = "old-epoch"
			case "wrong-native-session":
				h.SessionID = "old-session"
			case "management-owner":
				h.OwnerKind = "management"
			case "missing-owner":
				h.OwnerID = ""
			case "manual-attempt":
				q.AttemptID = "foreign-attempt"
			}
			if err := db.Put(context.Background(), "hold", h.HoldID, "workspace", h); err != nil {
				t.Fatal(err)
			}
			if err := db.Put(context.Background(), "device", d.DeviceID, "", d); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Open(context.Background(), "workspace", q); err == nil || c.opens.Load() != 0 {
				t.Fatal("invalid holder opened SDK bytes", err, c.opens.Load())
			}
		})
	}
}

func TestHoldRevisionCASPreventsCreateAfterConcurrentOwnerChange(t *testing.T) {
	m, db, c, _, q := fixture(t, "socket")
	c.onPlan = func() {
		var h contracts.Hold
		if _, err := db.Get(context.Background(), "hold", q.HoldID, &h); err != nil {
			t.Fatal(err)
		}
		h.OwnerID = "replacement-owner"
		if err := db.Put(context.Background(), "hold", h.HoldID, "workspace", h); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Open(context.Background(), "workspace", q); !errors.Is(err, store.ErrConflict) || c.opens.Load() != 0 {
		t.Fatal("changed hold revision dispatched", err, c.opens.Load())
	}
}

func TestAttemptStreamClosureBelongsToExactRunAttemptAndDoesNotReleaseHold(t *testing.T) {
	m, db, c, _, q := fixture(t, "socket")
	var h contracts.Hold
	if _, err := db.Get(context.Background(), "hold", q.HoldID, &h); err != nil {
		t.Fatal(err)
	}
	h.OwnerKind, h.OwnerID = "run", "owned-run"
	run := contracts.Run{RunID: h.OwnerID, WorkspaceID: "workspace", DeviceIDs: []string{q.DeviceID}}
	a := contracts.Attempt{AttemptID: "owned-attempt", RunID: run.RunID, DeviceID: q.DeviceID, HoldID: q.HoldID, EpochAtStart: h.Epoch, SessionIDAtStart: h.SessionID}
	for _, doc := range []store.Doc{{Kind: "hold", ID: h.HoldID, Value: h}, {Kind: "run", ID: run.RunID, Value: run}, {Kind: "attempt", ID: a.AttemptID, Value: a}} {
		if err := db.Put(context.Background(), doc.Kind, doc.ID, "workspace", doc.Value); err != nil {
			t.Fatal(err)
		}
	}
	q.AttemptID = a.AttemptID
	r, err := m.Open(context.Background(), "workspace", q)
	cl := closure(t, db, r)
	if err != nil || cl.OwnerScope != "attempt" || cl.OwnerID != a.AttemptID || r.OwnerID != run.RunID {
		t.Fatal(r, cl, err)
	}
	run.CancelRequested = true
	if err := db.Put(context.Background(), "run", run.RunID, "workspace", run); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Verify(context.Background(), "workspace", r.StreamID); err == nil {
		t.Fatal("cancelled run retained SDK dispatch admission")
	}
	if _, err := m.Close(context.Background(), "workspace", r.StreamID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Get(context.Background(), "hold", q.HoldID, &h); err != nil || h.State != "active" || c.opens.Load() != 1 {
		t.Fatal("stream changed hold ownership", h, err)
	}
}

func TestShutdownCancelsInFlightCreateBeforeListingOwnedClosures(t *testing.T) {
	m, _, c, _, q := fixture(t, "forward")
	c.waitForCancel = make(chan struct{})
	opened := make(chan error, 1)
	go func() { _, err := m.Open(context.Background(), "workspace", q); opened <- err }()
	<-c.waitForCancel
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := m.CloseOwned(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-opened; err == nil {
		t.Fatal("cancelled create claimed ready")
	}
	r, err := m.Get(context.Background(), "workspace", q.StreamID)
	if err != nil || r.State != "closed" || c.opens.Load() != 1 || c.closes.Load() != 0 {
		t.Fatal("shutdown missed late resource or repeated an absent remove", r, err, c.opens.Load(), c.closes.Load())
	}
}

func TestReleasedHoldInvalidatesPairAndPublishedSDKStream(t *testing.T) {
	for _, kind := range []string{"socket", "shared-host"} {
		t.Run(kind, func(t *testing.T) {
			m, db, _, _, q := fixture(t, kind)
			r, err := m.Open(context.Background(), "workspace", q)
			if err != nil {
				t.Fatal(err)
			}
			var h contracts.Hold
			if _, err := db.Get(context.Background(), "hold", q.HoldID, &h); err != nil {
				t.Fatal(err)
			}
			h.State = "released"
			if err := db.Put(context.Background(), "hold", h.HoldID, "workspace", h); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Verify(context.Background(), "workspace", r.StreamID); err == nil {
				t.Fatal("released hold retained call admission")
			}
			if kind == "shared-host" {
				p := devicestream.PairingProof{PlatformIdentityRef: r.PlatformIdentityRef, ConnectionGeneration: r.ConnectionGeneration,
					AppID: r.AppID, HoldID: r.HoldID, Epoch: r.Epoch, NativeSessionID: r.NativeSessionID, SDKIdentity: "actual-sdk-handshake", ProofRef: "explicit-native-sdk-pairing"}
				if _, err := m.Pair(context.Background(), "workspace", r.StreamID, p); err == nil {
					t.Fatal("released hold paired SDK connection")
				}
				stored, err := m.Get(context.Background(), "workspace", r.StreamID)
				if err != nil || stored.State != "unpaired" || stored.Pairing != nil {
					t.Fatal("failed pair published readiness", stored, err)
				}
			}
		})
	}
}

func TestSocketRecoveryWithoutOwnerEvidenceKeepsResourceUnresolved(t *testing.T) {
	m, db, c, resolve, q := fixture(t, "socket")
	if _, err := m.Open(context.Background(), "workspace", q); err != nil {
		t.Fatal(err)
	}
	later, err := devicestream.New(db, map[string]devicestream.Carrier{"android": c}, resolve, "later-engine", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := later.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	r, err := later.Close(context.Background(), "workspace", q.StreamID)
	if err == nil || r.State != "unresolved" || c.opens.Load() != 1 || c.closes.Load() != 0 {
		t.Fatal("new process guessed original socket absence", r, err)
	}
}

type uncertainCloseConn struct {
	net.Conn
	closes *atomic.Int32
}

func (c *uncertainCloseConn) Close() error {
	c.closes.Add(1)
	_ = c.Conn.Close()
	return errors.New("fixture socket closure response unavailable")
}

func TestSocketCloseErrorDoesNotBecomeProofWhenRelayGoroutineEnds(t *testing.T) {
	m, db, c, _, q := fixture(t, "socket")
	var closes atomic.Int32
	c.wrap = func(conn net.Conn) net.Conn { return &uncertainCloseConn{Conn: conn, closes: &closes} }
	r, err := m.Open(context.Background(), "workspace", q)
	if err != nil {
		t.Fatal(err)
	}
	r, err = m.Close(context.Background(), "workspace", r.StreamID)
	if err == nil || r.State != "unresolved" || r.Operation != "close" || closes.Load() != 1 {
		t.Fatal(r, err, closes.Load())
	}
	r, err = m.Close(context.Background(), "workspace", r.StreamID)
	if err == nil || r.State != "unresolved" || closure(t, db, r).Status != "unresolved" || closes.Load() != 1 {
		t.Fatal("completed relay guessed clean closure or repeated unknown close", r, err, closes.Load())
	}
}
