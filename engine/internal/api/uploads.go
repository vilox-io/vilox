package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/store"
)

// uploadBytes caps one staged upload. IPA/APK artifacts and exported run
// bundles are large but never approach this bound; the cap exists so a
// malformed or hostile client cannot fill the workspace disk through this
// endpoint.
const uploadBytes = 2 << 30

// upload stages a browser-selected file inside the workspace's private
// `.vilox/uploads/` area and answers the absolute host path. The path is
// shaped for app.install and run.import, which both accept absolute paths.
// Files belong to the workspace: they share its lifetime and never leak
// into engine-global state.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	principal, err := s.authenticate(r)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	workspaceID := r.URL.Query().Get("workspaceId")
	if workspaceID == "" {
		http.Error(w, "workspace required", http.StatusBadRequest)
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
	r.Body = http.MaxBytesReader(w, r.Body, uploadBytes)
	reader, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "invalid upload", http.StatusBadRequest)
		return
	}
	part, err := reader.NextPart()
	if err != nil {
		http.Error(w, "invalid upload", http.StatusBadRequest)
		return
	}
	if part.FormName() != "file" {
		http.Error(w, "invalid upload", http.StatusBadRequest)
		return
	}
	name := filepath.Base(filepath.Clean(part.FileName()))
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		http.Error(w, "invalid file name", http.StatusBadRequest)
		return
	}
	dir := filepath.Join(workspace.Root, ".vilox", "uploads", store.ID("upload"))
	if err = os.MkdirAll(dir, 0755); err != nil {
		http.Error(w, "upload unavailable", http.StatusInternalServerError)
		return
	}
	target := filepath.Join(dir, name)
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		http.Error(w, "upload unavailable", http.StatusInternalServerError)
		return
	}
	_, copyErr := io.Copy(file, part)
	closeErr := file.Close()
	if copyErr != nil {
		os.Remove(target)
		var tooLarge *http.MaxBytesError
		if errors.As(copyErr, &tooLarge) {
			http.Error(w, "upload too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "upload failed", http.StatusInternalServerError)
		return
	}
	if closeErr != nil {
		os.Remove(target)
		http.Error(w, "upload failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"path": target})
}
