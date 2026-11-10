package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type studioResourcesCursor struct {
	Workspace string               `json:"workspace"`
	Position  store.StudioPosition `json:"position"`
}

func decodeStudioResourcesCursor(encoded, workspace string) (studioResourcesCursor, error) {
	var cursor studioResourcesCursor
	invalid := errors.New("STUDIO_RESOURCES_CURSOR_INVALID")
	if len(encoded) > 8192 {
		return cursor, invalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return cursor, invalid
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&cursor) != nil || decoder.Decode(new(any)) != io.EOF || cursor.Workspace != workspace || cursor.Position.Created == "" || cursor.Position.ID == "" {
		return cursor, invalid
	}
	return cursor, nil
}

func (s *Server) studioResourcesPage(ctx context.Context, workspace string, params map[string]any) (any, error) {
	request, err := decodeParams[struct {
		Limit  int    `json:"limit"`
		Cursor string `json:"cursor"`
	}](params)
	if err != nil {
		return nil, err
	}
	if request.Limit == 0 {
		request.Limit = 50
	}
	var after *store.StudioPosition
	if request.Cursor != "" {
		cursor, err := decodeStudioResourcesCursor(request.Cursor, workspace)
		if err != nil {
			return nil, err
		}
		after = &cursor.Position
	}
	// Each page reads current facts at its own asOf. Stable creation keys let
	// callers continue while unrelated inputs/history change; new rows appear
	// on an explicit first-page refresh, never through hidden retry.
	value, asOf, err := s.Store.Snapshot(ctx, func(ctx context.Context) (any, error) {
		return s.Store.StudioResourceRows(ctx, workspace, after, request.Limit, studioPageBytes)
	})
	if err != nil {
		return nil, err
	}
	rows := value.(store.StudioResourceRows)
	result := contracts.StudioResourcesPage{WorkspaceID: workspace, AsOf: asOf, Items: rows.Items, Rejected: rows.Rejected}
	if rows.Next != nil {
		raw, err := json.Marshal(studioResourcesCursor{workspace, *rows.Next})
		if err != nil {
			return nil, err
		}
		result.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
		if len(result.NextCursor) > 8192 {
			return nil, errors.New("STUDIO_RESOURCES_ITEM_TOO_LARGE")
		}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	if len(raw) > studioPageBytes {
		return nil, errors.New("STUDIO_RESOURCES_TOO_LARGE")
	}
	return result, nil
}
