package api

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type blockedEvidenceWriter struct {
	header  http.Header
	entered chan struct{}
	unblock chan struct{}
}

func (w *blockedEvidenceWriter) Header() http.Header { return w.header }
func (w *blockedEvidenceWriter) WriteHeader(int)     {}
func (w *blockedEvidenceWriter) Write([]byte) (int, error) {
	close(w.entered)
	<-w.unblock
	return 0, io.ErrClosedPipe
}

func TestEvidenceReadRetainsReservationUntilHTTPWriterFinishes(t *testing.T) {
	s, _ := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	token, err := s.Auth.Client(ctx, "raw-reader", "desktop", []string{"view", "evidence.raw"})
	if err != nil {
		t.Fatal(err)
	}
	s.Evidence, err = evidence.New(s.Store, s.Privacy)
	if err != nil {
		t.Fatal(err)
	}
	item, err := s.Evidence.Put(ctx, "w", "response_body", bytes.Repeat([]byte("r"), 4<<20), true, "unverified")
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(contracts.APIRequest{WorkspaceID: "w", Method: "evidence.read", Params: map[string]any{"evidenceId": item.EvidenceID, "raw": true}})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("POST", "/rpc", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	writer := &blockedEvidenceWriter{header: http.Header{}, entered: make(chan struct{}), unblock: make(chan struct{})}
	done := make(chan struct{})
	go func() { defer close(done); s.rpc(writer, request) }()
	<-writer.entered
	var releases []func()
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	for {
		_, _, release, readErr := s.Evidence.ReadOwned(ctx, item.EvidenceID, "w", "concurrent-reader", true)
		if readErr != nil {
			break
		}
		releases = append(releases, release)
	}
	close(writer.unblock)
	<-done
	_, _, release, err := s.Evidence.ReadOwned(ctx, item.EvidenceID, "w", "after-disconnect", true)
	if err != nil {
		t.Fatal("HTTP writer failure leaked the retained response reservation", err)
	}
	release()
}
