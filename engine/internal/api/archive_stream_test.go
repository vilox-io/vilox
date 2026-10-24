package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/runtimecontrol"
)

func TestArchiveStreamHoldsChunkBudgetThroughWriteAndClosesOnFailure(t *testing.T) {
	s, _ := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	var err error
	s.Evidence, err = evidence.New(s.Store)
	if err != nil {
		t.Fatal(err)
	}
	operator, err := s.Auth.Operator(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 900000)
	if _, err = rand.Read(data); err != nil {
		t.Fatal(err)
	}
	archive, err := s.Evidence.ExportDownload(ctx, "w", "run", operator.ID, map[string]any{"body": base64.StdEncoding.EncodeToString(data)})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("GET", "/report/archive?workspace=w&archive="+archive.ArchiveID, nil)
	request = request.WithContext(context.WithValue(ctx, transportKey{}, transportIdentity{Verified: true, Operator: true}))
	writer := &blockedEvidenceWriter{header: http.Header{}, entered: make(chan struct{}), unblock: make(chan struct{})}
	done := make(chan struct{})
	var once sync.Once
	go func() { defer close(done); s.reportArchiveStream(writer, request) }()
	t.Cleanup(func() { once.Do(func() { close(writer.unblock) }); <-done })
	select {
	case <-writer.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not start")
	}
	state := s.Store.EvidenceState()
	state.ReadGate.Lock()
	held := state.WorkspaceReadBytes["w"]
	state.ReadGate.Unlock()
	if held < archive.ChunkBytes {
		t.Fatal("stream released memory before write", held)
	}
	duplicate := httptest.NewRecorder()
	s.reportArchiveStream(duplicate, request)
	if duplicate.Code != 409 {
		t.Fatal("duplicate archive consumer admitted", duplicate.Code)
	}
	once.Do(func() { close(writer.unblock) })
	<-done
	state.ReadGate.Lock()
	held = state.ReadBytes
	state.ReadGate.Unlock()
	if held != 0 {
		t.Fatal("failed stream leaked lease", held)
	}
	if _, err = s.Evidence.ArchiveInfo(ctx, "w", operator.ID, archive.ArchiveID); err == nil {
		t.Fatal("failed stream left temporary archive")
	}
}

func TestArchiveStreamRejectsNonOperatorAndAmbiguousScope(t *testing.T) {
	s, _ := testAPI(t)
	request := httptest.NewRequest("GET", "/report/archive?workspace=w&archive=a", nil)
	writer := httptest.NewRecorder()
	s.reportArchiveStream(writer, request)
	if writer.Code != 403 {
		t.Fatal(writer.Code)
	}
	request = httptest.NewRequest("GET", "/report/archive?workspace=w&workspace=other&archive=a", nil)
	request = request.WithContext(context.WithValue(request.Context(), transportKey{}, transportIdentity{Verified: true, Operator: true}))
	writer = httptest.NewRecorder()
	s.reportArchiveStream(writer, request)
	if writer.Code != 400 {
		t.Fatal(writer.Code)
	}
}

// Model a blocked HTTP socket: cancelling the request must interrupt Write,
// while the domain remains admitted until its chunk and archive are released.
type deadlineArchiveWriter struct {
	blockedEvidenceWriter
	once sync.Once
}

func (w *deadlineArchiveWriter) SetWriteDeadline(deadline time.Time) error {
	if !deadline.After(time.Now()) {
		w.once.Do(func() { close(w.unblock) })
	}
	return nil
}

func TestArchiveStreamDrainInterruptsWriteBeforeDomainShutdown(t *testing.T) {
	for _, stopFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "active_write", true: "closed_admission"}[stopFirst], func(t *testing.T) {
			s, _ := testAPI(t)
			ctx := context.Background()
			if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
				t.Fatal(err)
			}
			operator, err := s.Auth.Operator(ctx)
			if err != nil {
				t.Fatal(err)
			}
			archive, err := s.Evidence.ExportDownload(ctx, "w", "run", operator.ID, map[string]any{"body": "actual report"})
			if err != nil {
				t.Fatal(err)
			}
			s.Runtime, err = runtimecontrol.NewLifecycle(runtimecontrol.Paths{Root: filepath.Join(t.TempDir(), "registry")}, runtimecontrol.Instance{RuntimeID: "exact"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest("GET", "/report/archive?workspace=w&archive="+archive.ArchiveID, nil)
			request = request.WithContext(context.WithValue(ctx, transportKey{}, transportIdentity{Verified: true, Operator: true}))
			writer := &deadlineArchiveWriter{blockedEvidenceWriter: blockedEvidenceWriter{header: http.Header{}, entered: make(chan struct{}), unblock: make(chan struct{})}}
			done := make(chan struct{})
			defer func() { _ = writer.SetWriteDeadline(time.Now()); <-done }()
			stop := func() ownedResponse {
				t.Helper()
				result, err := s.runtimeOperation(ctx, contracts.APIRequest{Method: "engine.stop", Params: map[string]any{"expectedRuntimeId": "exact", "drain": true}})
				if err != nil {
					t.Fatal(err)
				}
				return result.(ownedResponse)
			}
			var receipt ownedResponse
			if stopFirst {
				receipt = stop()
			}
			var output http.ResponseWriter = writer
			rejected := httptest.NewRecorder()
			if stopFirst {
				output = rejected
			}
			go func() { defer close(done); s.reportArchiveStream(output, request) }()
			if !stopFirst {
				select {
				case <-writer.entered:
				case <-time.After(5 * time.Second):
					t.Fatal("write did not start")
				}
				status, err := s.Runtime.Status(ctx)
				if err != nil || status.InFlight != 1 {
					t.Fatal("archive was not admitted", status, err)
				}
				receipt = stop()
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("drain did not cancel archive write")
			}
			if stopFirst && rejected.Code != http.StatusConflict {
				t.Fatal("closed admission accepted archive", rejected.Code)
			}
			status, err := s.Runtime.Status(ctx)
			if err != nil || status.InFlight != 0 {
				t.Fatal("archive admission leaked", status, err)
			}
			state := s.Store.EvidenceState()
			state.ReadGate.Lock()
			remaining := state.ReadBytes
			state.ReadGate.Unlock()
			if remaining != 0 {
				t.Fatal("archive chunk leaked", remaining)
			}
			if _, err := s.Evidence.ArchiveInfo(ctx, "w", operator.ID, archive.ArchiveID); err == nil {
				t.Fatal("archive cleanup not completed")
			}
			closed := make(chan struct{})
			s.Runtime.SetShutdown(func(context.Context) error { close(closed); return nil }, nil)
			receipt.release()
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Fatal("domain shutdown did not follow archive closure")
			}
		})
	}
}
