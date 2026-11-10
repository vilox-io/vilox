package api

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
)

func (s *Server) deleteInvalidStudioHistory(ctx context.Context, workspace string, params map[string]any) (any, error) {
	request, err := decodeParams[struct {
		Documents []contracts.StudioHistoryDeletion `json:"documents"`
	}](params)
	if err != nil {
		return nil, err
	}
	sessions := []string{}
	for _, document := range request.Documents {
		if document.Collection == "sessions" {
			sessions = append(sessions, document.DocumentID)
		}
	}
	// Existing owner paths release runMu before entering Netplane. Keep the
	// registry order Netplane -> run owner -> Store for this atomic deletion.
	err = s.Net.WithInactiveHistorySessions(sessions, func() error { return s.Orchestrator.DeleteInvalidStudioHistory(ctx, workspace, request.Documents) })
	if err != nil {
		return nil, err
	}
	return contracts.StudioHistoryDeleted{Deleted: request.Documents}, nil
}

type studioHistoryBlockerCursor struct {
	Workspace  string                             `json:"workspace"`
	Collection string                             `json:"collection"`
	DocumentID string                             `json:"documentId"`
	AsOf       string                             `json:"asOf"`
	Position   store.StudioHistoryBlockerPosition `json:"position"`
}

func decodeStudioHistoryBlockerCursor(value, workspace, collection, id string) (studioHistoryBlockerCursor, error) {
	var cursor studioHistoryBlockerCursor
	invalid := errors.New("STUDIO_HISTORY_BLOCKERS_CURSOR_INVALID")
	if len(value) > 8192 {
		return cursor, invalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return cursor, invalid
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&cursor) != nil || decoder.Decode(new(any)) != io.EOF || cursor.Workspace != workspace || cursor.Collection != collection || cursor.DocumentID != id || !studioRevision(cursor.AsOf) || cursor.Position.Kind == "" || cursor.Position.ID == "" || cursor.Position.MatchedOwnerID == "" || cursor.Position.ReferencePath == "" {
		return cursor, invalid
	}
	return cursor, nil
}

func (s *Server) studioHistoryBlockers(ctx context.Context, p authz.Principal, workspace string, params map[string]any) (any, error) {
	request, err := decodeParams[struct {
		Collection string `json:"collection"`
		DocumentID string `json:"documentId"`
		Limit      int    `json:"limit"`
		Cursor     string `json:"cursor"`
	}](params)
	if err != nil {
		return nil, err
	}
	if request.Limit == 0 {
		request.Limit = 50
	}
	var after *store.StudioHistoryBlockerPosition
	expected := ""
	if request.Cursor != "" {
		cursor, err := decodeStudioHistoryBlockerCursor(request.Cursor, workspace, request.Collection, request.DocumentID)
		if err != nil {
			return nil, err
		}
		after, expected = &cursor.Position, cursor.AsOf
	}
	// Registry gates are sampled and released before the SQLite snapshot. No new
	// nested locks or long-held network/execution gate is added by this read.
	registry := []contracts.StudioHistoryBlocker{}
	if request.Collection == "runs" {
		if item := s.Orchestrator.StudioHistoryRunBlocker(request.DocumentID); item != nil {
			registry = append(registry, *item)
		}
	}
	if request.Collection == "sessions" {
		if item := s.Net.StudioHistorySessionBlocker(request.DocumentID); item != nil {
			registry = append(registry, *item)
		}
	}
	value, asOf, err := s.Store.Snapshot(ctx, func(ctx context.Context) (any, error) {
		current, err := s.Store.Seq(ctx)
		if err != nil {
			return nil, err
		}
		if expected != "" && current != expected {
			return nil, errors.New("STUDIO_HISTORY_BLOCKERS_STALE")
		}
		return s.Store.StudioHistoryBlockerRows(ctx, workspace, request.Collection, request.DocumentID, after, request.Limit)
	})
	if err != nil {
		return nil, err
	}
	rows := value.(store.StudioHistoryBlockerRows)
	result := contracts.StudioHistoryBlockersPage{Collection: request.Collection, DocumentID: request.DocumentID, Revision: rows.Revision, AsOf: asOf, Blockers: rows.Items, RegistryBlockers: registry}
	// The ownership graph can contain a global or another workspace's resource.
	// Preserve the caller's normal view boundary rather than exposing its fields.
	for _, items := range [][]contracts.StudioHistoryBlocker{result.Blockers, result.RegistryBlockers} {
		for _, item := range items {
			if !p.Has("view", item.WorkspaceID) {
				return nil, errors.New("FORBIDDEN")
			}
		}
	}
	if rows.Next != nil {
		raw, err := json.Marshal(studioHistoryBlockerCursor{workspace, request.Collection, request.DocumentID, asOf, *rows.Next})
		if err != nil {
			return nil, err
		}
		result.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
		if len(result.NextCursor) > 8192 {
			return nil, errors.New("STUDIO_HISTORY_BLOCKERS_TOO_LARGE")
		}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	if len(raw) > studioPageBytes {
		return nil, errors.New("STUDIO_HISTORY_BLOCKERS_TOO_LARGE")
	}
	return result, nil
}
