package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestArchiveReadRetainsSharedBudgetUntilHTTPWriterCompletes(t *testing.T) {
	s, _ := testAPI(t)
	ctx := context.Background()
	if err := s.Store.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	token, err := s.Auth.Client(ctx, "archive-reader", "desktop", []string{"view"})
	if err != nil {
		t.Fatal(err)
	}
	s.Evidence, err = evidence.New(s.Store, s.Privacy)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 900000)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	archive, err := s.Evidence.ExportDownload(ctx, "w", "run", "archive-reader", "share", map[string]any{"body": base64.StdEncoding.EncodeToString(data)}, "")
	if err != nil || archive.ByteLength <= archive.ChunkBytes {
		t.Fatal(archive, err)
	}
	body, _ := json.Marshal(contracts.APIRequest{WorkspaceID: "w", Method: "report.exportRead", Params: map[string]any{"archiveId": archive.ArchiveID, "offset": 0}})
	request := httptest.NewRequest("POST", "/rpc", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	writer := &blockedEvidenceWriter{header: http.Header{}, entered: make(chan struct{}), unblock: make(chan struct{})}
	done := make(chan struct{})
	var unblock sync.Once
	go func() { defer close(done); s.rpc(writer, request) }()
	t.Cleanup(func() { unblock.Do(func() { close(writer.unblock) }); <-done })
	select {
	case <-writer.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("archive response never reached HTTP writer")
	}
	state := s.Store.EvidenceState()
	state.ReadGate.Lock()
	held := state.WorkspaceReadBytes["w"]
	state.ReadGate.Unlock()
	if held <= archive.ChunkBytes {
		t.Fatal("archive response escaped shared memory accounting", held)
	}
	var releases []func()
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	for i := 0; i < 200; i++ {
		_, release, err := s.Evidence.ReadArchive(ctx, "w", "archive-reader", archive.ArchiveID, 0)
		if err != nil {
			break
		}
		releases = append(releases, release)
	}
	if len(releases) == 200 {
		t.Fatal("archive read budget never bounded concurrent retained chunks")
	}
	unblock.Do(func() { close(writer.unblock) })
	<-done
	_, release, err := s.Evidence.ReadArchive(ctx, "w", "archive-reader", archive.ArchiveID, 0)
	if err != nil {
		t.Fatal("failed HTTP write leaked response memory lease", err)
	}
	release()
	for _, release := range releases {
		release()
	}
	state.ReadGate.Lock()
	defer state.ReadGate.Unlock()
	if state.ReadBytes != 0 || len(state.WorkspaceReadBytes) != 0 {
		t.Fatal("archive read reservations leaked", state.ReadBytes)
	}
}
