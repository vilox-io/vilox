package api

import (
	"encoding/json"
	"fmt"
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

	after, e := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	if e != nil {
		after, _ = strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	}
	if after < 0 {
		http.Error(w, "invalid event sequence", 400)
		return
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
		events, e := s.Store.Events(r.Context(), after, workspace, 100)
		if e != nil {
			return
		}
		for _, event := range events {
			if !permitted() {
				return
			}
			b, _ := json.Marshal(event)
			fmt.Fprintf(w, "id: %s\ndata: %s\n\n", event.Seq, b)
			after, _ = strconv.ParseInt(event.Seq, 10, 64)
		}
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
