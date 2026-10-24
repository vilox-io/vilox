package api

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"mime"
	"net/http"
	"strconv"
	"time"
)

// This byte transport belongs to the local operator's already exported archive.
// It does not create an export, accept a filesystem path or grant tool scopes.
func (s *Server) reportArchiveStream(w http.ResponseWriter, r *http.Request) {
	principal, err := s.authenticate(r)
	if err != nil || principal.Kind != "operator" {
		http.Error(w, "operator required", http.StatusForbidden)
		return
	}
	query := r.URL.Query()
	workspace, id := query.Get("workspace"), query.Get("archive")
	if len(query) != 2 || len(query["workspace"]) != 1 || len(query["archive"]) != 1 || workspace == "" || id == "" || principal.Require("view", workspace, false) != nil {
		http.Error(w, "invalid archive scope", http.StatusBadRequest)
		return
	}
	var current contracts.Workspace
	if _, err := s.Store.Get(r.Context(), "workspace", workspace, &current); err != nil {
		http.Error(w, "workspace unavailable", http.StatusNotFound)
		return
	}
	archive, err := s.Evidence.ArchiveInfo(r.Context(), workspace, principal.ID, id)
	if err != nil {
		http.Error(w, "archive unavailable", 404)
		return
	}
	key := workspace + "\x00" + principal.ID + "\x00" + id
	ctx, cancel := context.WithCancel(r.Context())
	if _, busy := s.archiveStreams.LoadOrStore(key, context.CancelFunc(cancel)); busy {
		cancel()
		http.Error(w, "archive is already streaming", 409)
		return
	}
	var finish func()
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if err := s.Evidence.CloseArchive(cleanup, workspace, principal.ID, id); err != nil {
			_ = s.Store.Append(cleanup, workspace, "report.archive_cleanup_unconfirmed", id, map[string]any{"reason": "stream cleanup could not be confirmed"})
		}
		s.archiveStreams.Delete(key)
		cancel()
		if finish != nil {
			finish()
		}
	}()
	if s.archiveClosing.Load() {
		http.Error(w, "engine is closing", 409)
		return
	}
	// Register before domain admission. Stop either sees this cancellation
	// handle, or closes admission before Begin; there is no untracked stream.
	if s.Runtime != nil {
		finish, err = s.Runtime.Begin(false)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
	}
	r = r.WithContext(ctx)
	writeStopped := make(chan struct{})
	stopWrite := context.AfterFunc(ctx, func() {
		defer close(writeStopped)
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now())
	})
	defer func() {
		if !stopWrite() {
			<-writeStopped
		}
	}()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": archive.FileName}))
	w.Header().Set("Content-Length", strconv.FormatInt(archive.ByteLength, 10))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	for offset := int64(0); offset < archive.ByteLength; {
		chunk, data, release, e := s.Evidence.ReadArchiveBytes(r.Context(), workspace, principal.ID, id, offset)
		if e != nil {
			return
		}
		if chunk.Offset != offset || chunk.ByteLength != archive.ByteLength {
			release()
			return
		}
		n, writeErr := w.Write(data)
		release()
		if writeErr != nil || n != len(data) {
			return
		}
		offset += int64(n)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if r.Context().Err() != nil {
			return
		}
	}
}

func (s *Server) cancelArchiveStreams() {
	s.archiveClosing.Store(true)
	s.archiveStreams.Range(func(_, value any) bool { value.(context.CancelFunc)(); return true })
}
