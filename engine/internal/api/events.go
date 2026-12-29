package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	workspace := r.URL.Query().Get("workspace")
	principal, err := s.authenticate(r)
	if err != nil {
		http.Error(w, "forbidden", 403)
		return
	}
	permitted := func() bool {
		return s.workspaceViewAllowed(r.Context(), principal, workspace)
	}
	if !permitted() {
		http.Error(w, "forbidden", 403)
		return
	}

	if sessionID := r.URL.Query().Get("captureSession"); sessionID != "" {
		if workspace == "" || len(sessionID) > 128 || s.Net == nil {
			http.Error(w, "invalid capture session", http.StatusBadRequest)
			return
		}
		s.captureSessionsMu.Lock()
		if s.captureSessions == nil {
			s.captureSessions = make(map[string]string)
		}
		if _, exists := s.captureSessions[sessionID]; exists {
			s.captureSessionsMu.Unlock()
			http.Error(w, "capture session already connected", http.StatusConflict)
			return
		}
		s.captureSessions[sessionID] = workspace
		s.captureSessionsMu.Unlock()
		defer func() {
			s.captureSessionsMu.Lock()
			delete(s.captureSessions, sessionID)
			err := s.Net.StopStudioSession(context.Background(), workspace, sessionID)
			s.captureSessionsMu.Unlock()
			if err != nil {
				slog.Error("Studio capture session cleanup failed", "workspace", workspace, "error", err)
			}
		}()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for permitted() {
			owners, changed := s.Net.CaptureOwners(workspace, sessionID)
			for id, owner := range owners {
				if owner.WorkspaceID != workspace && !s.workspaceViewAllowed(r.Context(), principal, owner.WorkspaceID) {
					delete(owners, id)
				}
			}
			data, err := json.Marshal(owners)
			if err != nil {
				return
			}
			if _, err := fmt.Fprintf(w, "event: capture.owners\ndata: %s\n\n", data); err != nil {
				return
			}
			flusher.Flush()
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
			case <-changed:
			}
		}
		return
	}

	cursor := r.Header.Get("Last-Event-ID")
	if cursor == "" {
		cursor = r.URL.Query().Get("after")
	}
	after := int64(-1)
	if cursor != "" {
		after, err = strconv.ParseInt(cursor, 10, 64)
		if err != nil || after < 0 {
			http.Error(w, "invalid event sequence", http.StatusBadRequest)
			return
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	f, ok := w.(http.Flusher)
	if !ok {
		return
	}
	for {
		wake := s.Store.Wake()
		if !permitted() {
			return
		}
		events, scanned, err := s.Store.Events(r.Context(), after, workspace, 100)
		if err != nil {
			return
		}
		for _, event := range events {
			if !permitted() {
				return
			}
			b, _ := json.Marshal(event)
			fmt.Fprintf(w, "id: %s\ndata: %s\n\n", event.Seq, b)
		}
		// A scoped stream may have scanned only other workspaces. An SSE
		// id-only block advances its cursor without emitting a message.
		if workspace != "" && scanned > after && (len(events) == 0 || events[len(events)-1].Seq != strconv.FormatInt(scanned, 10)) {
			fmt.Fprintf(w, "id: %d\n\n", scanned)
		}
		after = scanned
		if len(events) == 100 {
			f.Flush()
			continue
		}
		fmt.Fprint(w, ": keepalive\n\n")
		f.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-wake:
		case <-time.After(10 * time.Second):
		}
	}
}

func (s *Server) deviceLogs(w http.ResponseWriter, r *http.Request) {
	principal, err := s.authenticate(r)
	if err != nil || !s.workspaceViewAllowed(r.Context(), principal, "") {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	s.Logs.ServeHTTP(w, r)
}
