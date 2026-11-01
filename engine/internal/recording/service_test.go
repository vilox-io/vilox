package recording

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type blockedProvider struct {
	providers.Provider
	armed            atomic.Bool
	entered, release chan struct{}
}

func (p *blockedProvider) ProbeControl(ctx context.Context, d contracts.Device) error {
	if p.armed.CompareAndSwap(true, false) {
		close(p.entered)
		select {
		case <-p.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return p.Provider.ProbeControl(ctx, d)
}
func fixture(t *testing.T) (*Service, *testdevice.Provider, *blockedProvider, contracts.Hold) {
	t.Helper()
	ctx := context.Background()
	db, e := store.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	p, _ := testdevice.New(t.TempDir())
	t.Cleanup(func() { p.Close() })
	wrapped := &blockedProvider{Provider: p, entered: make(chan struct{}), release: make(chan struct{})}
	ev, e := evidence.New(db)
	if e != nil {
		t.Fatal(e)
	}
	if e = db.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}); e != nil {
		t.Fatal(e)
	}
	if e = db.Put(ctx, "principal", "owner", "", authz.Principal{ID: "owner", Kind: "client", Scopes: []string{"control.manual"}, Workspaces: []string{"w"}}); e != nil {
		t.Fatal(e)
	}
	a := authority.New(db, ev, []providers.Provider{wrapped})
	if _, e = a.List(ctx, true); e != nil {
		t.Fatal(e)
	}
	if e = a.ProbeControls(ctx); e != nil {
		t.Fatal(e)
	}
	h, e := a.Acquire(ctx, "w", "fake-device", "owner", "manual")
	if e != nil {
		t.Fatal(e)
	}
	o := orchestrator.New(db, a, authz.New(db), ev, nil, nil)
	return New(db, a, o.SaveDraft), p, wrapped, h
}
func observed(t *testing.T, s *Service, h contracts.Hold) contracts.Observation {
	t.Helper()
	o, e := s.Authority.Observe(context.Background(), "w", h.HoldID, contracts.ObserveCombined, providers.CaptureOptions{})
	if e != nil {
		t.Fatal(e)
	}
	return o
}
func tap(rec contracts.RecordingSession, o contracts.Observation, id string) Request {
	return Request{RecordingID: rec.RecordingID, OperationID: id, Operation: "tap", ObservationID: o.ObsID, Params: map[string]any{"selector": map[string]any{"id": "login"}}}
}
func TestRecordingUsesAuthoritySQLiteAndOneDraft(t *testing.T) {
	s, p, _, h := fixture(t)
	ctx := context.Background()
	rec, e := s.Start(ctx, "w", "owner", h.HoldID, "录制")
	if e != nil {
		t.Fatal(e)
	}
	o := observed(t, s, h)
	result, e := s.Input(ctx, "w", "owner", tap(rec, o, "recorded-input"))
	if e != nil || result.Input.Settlement != "settled_ok" || len(result.Recording.Steps) != 1 || !strings.Contains(result.Recording.Source, `.locator({"id":"login"}).click({"app":"dev.vilox.fixture"})`) {
		t.Fatal(result, e)
	}
	again, e := s.Input(ctx, "w", "owner", tap(rec, o, "recorded-input"))
	if e != nil || len(p.Commands()) != 1 || len(again.Recording.Steps) != 1 {
		t.Fatal("replayed", p.Commands(), again, e)
	}
	changed := tap(rec, o, "recorded-input")
	changed.Params = map[string]any{"selector": map[string]any{"id": "elsewhere"}}
	if _, e = s.Input(ctx, "w", "owner", changed); e == nil {
		t.Fatal("changed payload accepted")
	}
	finished, e := s.Stop(ctx, "w", "owner", rec.RecordingID)
	if e != nil || finished.State != "stopped" || finished.Draft.CaseID == "" {
		t.Fatal(finished, e)
	}
	s.Stop(ctx, "w", "owner", rec.RecordingID)
	drafts, e := s.Store.List(ctx, "case_draft", "w")
	if e != nil || len(drafts) != 1 {
		t.Fatal(drafts, e)
	}
	if _, e = s.Status(ctx, "w", "other", rec.RecordingID); e == nil {
		t.Fatal("foreign read")
	}
	if _, e = s.Input(ctx, "w", "other", tap(rec, o, "foreign")); e == nil {
		t.Fatal("foreign borrowed hold")
	}
}
func TestRecordingStopBeforeAuthorityAdmissionDispatchesNothing(t *testing.T) {
	s, p, wrapped, h := fixture(t)
	ctx := context.Background()
	rec, e := s.Start(ctx, "w", "owner", h.HoldID, "")
	if e != nil {
		t.Fatal(e)
	}
	o := observed(t, s, h)
	wrapped.armed.Store(true)
	d, e := s.Authority.Device(ctx, h.DeviceID)
	if e != nil {
		t.Fatal(e)
	}
	d.Control.CheckedAt = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	if e = s.Store.Put(ctx, "device", d.DeviceID, "", d); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { _, e := s.Input(ctx, "w", "owner", tap(rec, o, "late")); done <- e }()
	select {
	case <-wrapped.entered:
	case e := <-done:
		t.Fatal("input returned before race boundary", e)
	case <-time.After(5 * time.Second):
		t.Fatal("input did not reach control probe")
	}
	stopped, e := s.Stop(ctx, "w", "owner", rec.RecordingID)
	if e != nil || stopped.State != "incomplete" || stopped.PendingOperationID != "late" {
		t.Fatal(stopped, e)
	}
	close(wrapped.release)
	<-done
	if len(p.Commands()) != 0 {
		t.Fatal("late input escaped", p.Commands())
	}
	state, e := s.Status(ctx, "w", "owner", rec.RecordingID)
	if e != nil || len(state.Steps) != 0 {
		t.Fatal(state, e)
	}
}
func TestRecordingUnknownAndPublicationFailureNeverReplay(t *testing.T) {
	s, p, _, h := fixture(t)
	ctx := context.Background()
	rec, e := s.Start(ctx, "w", "owner", h.HoldID, "")
	if e != nil {
		t.Fatal(e)
	}
	o := observed(t, s, h)
	p.SetInputFault("lost", "disconnect")
	result, e := s.Input(ctx, "w", "owner", tap(rec, o, "lost"))
	if e != nil || result.Recording.State != "incomplete" || len(result.Recording.Steps) != 0 {
		t.Fatal(result, e)
	}
	s.Input(ctx, "w", "owner", tap(rec, o, "lost"))
	if len(p.Commands()) != 1 {
		t.Fatal("unknown replay")
	}
	state, e := s.Stop(ctx, "w", "owner", rec.RecordingID)
	if e != nil || state.State != "incomplete" || state.Draft.CaseID != "" {
		t.Fatal(state, e)
	}
	s2, _, _, h2 := fixture(t)
	rec2, e := s2.Start(ctx, "w", "owner", h2.HoldID, "")
	if e != nil {
		t.Fatal(e)
	}
	var saves atomic.Int32
	s2.SaveDraft = func(context.Context, string, string, string, string, string, map[string]any, *int64) (map[string]any, error) {
		saves.Add(1)
		return nil, errors.New("disk unavailable")
	}
	if state, e = s2.Stop(ctx, "w", "owner", rec2.RecordingID); e == nil || state.State != "incomplete" {
		t.Fatal(state, e)
	}
	state, e = s2.Stop(ctx, "w", "owner", rec2.RecordingID)
	if e != nil || state.State != "incomplete" || saves.Load() != 1 || state.ErrorCode != "RECORDING_DRAFT_UNCONFIRMED" {
		t.Fatal(state, e, saves.Load())
	}
}

func TestRecordingStatusReadsClosedHoldAndRetainsPendingIdentity(t *testing.T) {
	for _, mutation := range []string{"closed", "session", "epoch"} {
		t.Run(mutation, func(t *testing.T) {
			s, _, _, h := fixture(t)
			ctx := context.Background()
			rec, e := s.Start(ctx, "w", "owner", h.HoldID, "")
			if e != nil {
				t.Fatal(e)
			}
			var private session
			_, e = s.Store.GetInWorkspace(ctx, "recording_session", rec.RecordingID, "w", &private)
			if e != nil {
				t.Fatal(e)
			}
			private.PendingOperationID = "original-pending"
			op := operation{RecordingID: rec.RecordingID, Principal: "owner", Step: contracts.RecordedStep{OperationID: "original-pending", Operation: "tap", Params: map[string]any{"selector": map[string]any{"id": "login"}}}}
			if e = s.Store.Batch(ctx, []store.Doc{{Kind: "recording_session", ID: rec.RecordingID, Workspace: "w", Value: private}, {Kind: "recording_operation", ID: "original-pending", Workspace: "w", Value: op}}, "fixture", "pending", nil); e != nil {
				t.Fatal(e)
			}
			d, e := s.Authority.Device(ctx, h.DeviceID)
			if e != nil {
				t.Fatal(e)
			}
			switch mutation {
			case "closed":
				h.State = "released"
				if e = s.Store.Put(ctx, "hold", h.HoldID, "w", h); e != nil {
					t.Fatal(e)
				}
			case "session":
				d.SessionID = "replacement"
			case "epoch":
				d.Epoch = "replacement-epoch"
			}
			if e = s.Store.Put(ctx, "device", d.DeviceID, "", d); e != nil {
				t.Fatal(e)
			}
			state, e := s.Status(ctx, "w", "owner", rec.RecordingID)
			if e != nil || state.State != "incomplete" || state.PendingOperationID != "original-pending" || state.ErrorCode != "RECORDING_HOLD_CHANGED" || state.Draft.CaseID != "" || len(state.Steps) != 0 {
				t.Fatal(state, e)
			}
			if _, e = s.Status(ctx, "w", "other", rec.RecordingID); e == nil {
				t.Fatal("foreign status admitted")
			}
		})
	}
}

func TestRecordingFullAdmissionRejectsReplacementNativeSession(t *testing.T) {
	s, p, _, h := fixture(t)
	ctx := context.Background()
	rec, e := s.Start(ctx, "w", "owner", h.HoldID, "")
	if e != nil {
		t.Fatal(e)
	}
	var private session
	revision, e := s.Store.GetInWorkspace(ctx, "recording_session", rec.RecordingID, "w", &private)
	if e != nil {
		t.Fatal(e)
	}
	d, e := s.Authority.Device(ctx, h.DeviceID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = p.StopSession(ctx, d); e != nil {
		t.Fatal(e)
	}
	hello, e := p.OpenSession(ctx, d)
	if e != nil {
		t.Fatal(e)
	}
	d.SessionID = hello.Session.SessionID
	d.Control.SessionID = d.SessionID
	d.Control.CheckedAt = store.Now()
	h.SessionID = d.SessionID
	if e = s.Store.Batch(ctx, []store.Doc{{Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "hold", ID: h.HoldID, Workspace: "w", Value: h}}, "fixture", "replacement", nil); e != nil {
		t.Fatal(e)
	}
	guarded := authority.WithRecordingAdmission(ctx, "w", rec.RecordingID, revision)
	input, e := s.Authority.Input(guarded, "w", h.HoldID, "", "old-recording", "act", map[string]any{"app": "dev.vilox.fixture", "action": map[string]any{"kind": "tap"}, "target": map[string]any{"selector": map[string]any{"id": "login"}}, "timeoutMs": 30000}, "")
	if e == nil || len(p.Commands()) != 0 || s.Store.DispatchError() != nil {
		t.Fatal("old recording entered new native session", input, e, p.Commands())
	}
	var retained contracts.NativeInput
	if _, e = s.Store.Get(ctx, "input", "old-recording", &retained); !errors.Is(e, store.ErrNotFound) {
		t.Fatal("replacement acquired input", retained, e)
	}
	status, e := s.Status(ctx, "w", "owner", rec.RecordingID)
	if e != nil || status.State != "incomplete" || status.ErrorCode != "RECORDING_HOLD_CHANGED" {
		t.Fatal(status, e)
	}
}
