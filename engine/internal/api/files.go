package api

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/internal/casepkg"
)

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	principal, err := s.authenticate(r)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	workspaceID, name := r.URL.Query().Get("workspaceId"), r.URL.Query().Get("path")
	if workspaceID == "" || !filePathAllowed(name) {
		http.Error(w, "invalid file path", http.StatusBadRequest)
		return
	}
	if !s.workspaceViewAllowed(r.Context(), principal, workspaceID) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	workspace, err := s.workspace(r.Context(), workspaceID)
	if err != nil {
		http.Error(w, "workspace unavailable", http.StatusNotFound)
		return
	}
	root, err := os.OpenRoot(workspace.Root)
	if err != nil {
		http.Error(w, "workspace unavailable", http.StatusInternalServerError)
		return
	}
	defer root.Close()
	var file *os.File
	reference := strings.HasPrefix(name, "cases/")
	if reference {
		file, err = casepkg.OpenReference(root, name)
	} else {
		file, err = root.Open(name)
	}
	if errors.Is(err, fs.ErrNotExist) && path.Base(name) == "device.log" {
		file, err = root.Open(name + ".gz")
		if err == nil {
			w.Header().Set("Content-Encoding", "gzip")
		}
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
			http.Error(w, "file not found", http.StatusNotFound)
			return
		}
		http.Error(w, "file unavailable", http.StatusInternalServerError)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.Error(w, "file unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType(name))
	modified := info.ModTime()
	// Mutable files can change within a single Last-Modified second.
	if reference || path.Ext(name) == ".jsonl" || path.Ext(name) == ".log" {
		w.Header().Set("Cache-Control", "no-store")
		modified = time.Time{}
	}
	http.ServeContent(w, r, info.Name(), modified, file)
}

// Only run artifacts, exported bundles and named case reference PNGs are served.
func filePathAllowed(name string) bool {
	if !fs.ValidPath(name) {
		return false
	}
	return strings.HasPrefix(name, "runs/") || strings.HasPrefix(name, ".vilox/exports/") || casepkg.IsReferencePath(name)
}

func contentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".mp4":
		return "video/mp4"
	case ".json":
		return "application/json"
	case ".jsonl", ".log", ".txt", ".ts":
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}
