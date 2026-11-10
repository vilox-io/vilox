package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strconv"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

var studioCollections = map[string]string{"runs": "run", "drafts": "case_draft", "versions": "case_version", "sessions": "network_session"}
var studioDefinitions = map[string]string{"runs": "Run", "drafts": "CaseDraft", "versions": "CaseVersion", "sessions": "NetworkSession"}
var studioCollectionNames = []string{"runs", "drafts", "versions", "sessions"}

const studioPageBytes = 8 << 20

type studioCursor struct {
	Workspace  string               `json:"workspace"`
	Collection string               `json:"collection"`
	Revision   string               `json:"revision"`
	Position   store.StudioPosition `json:"position"`
}

func studioRevision(value string) bool {
	n, err := strconv.ParseInt(value, 10, 64)
	return err == nil && n >= 0 && strconv.FormatInt(n, 10) == value
}
func decodeStudioCursor(encoded, workspace, collection string) (studioCursor, error) {
	var cursor studioCursor
	if len(encoded) > 8192 {
		return cursor, errors.New("STUDIO_PAGE_CURSOR_INVALID")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return cursor, errors.New("STUDIO_PAGE_CURSOR_INVALID")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&cursor); err != nil || decoder.Decode(new(any)) != io.EOF || cursor.Workspace != workspace || cursor.Collection != collection || !studioRevision(cursor.Revision) || cursor.Position.Created == "" || cursor.Position.ID == "" {
		return cursor, errors.New("STUDIO_PAGE_CURSOR_INVALID")
	}
	return cursor, nil
}
func (s *Server) studioPage(ctx context.Context, workspace, collection, cursor string, limit int) (any, error) {
	if limit == 0 {
		limit = 50
	}
	kind, ok := studioCollections[collection]
	if !ok || workspace == "" || limit < 1 || limit > 100 {
		return nil, errors.New("STUDIO_PAGE_INVALID")
	}
	var after *store.StudioPosition
	var expected string
	if cursor != "" {
		decoded, err := decodeStudioCursor(cursor, workspace, collection)
		if err != nil {
			return nil, err
		}
		after = &decoded.Position
		expected = decoded.Revision
	}
	value, asOf, err := s.Store.Snapshot(ctx, func(ctx context.Context) (any, error) {
		revision, err := s.Store.StudioRevision(ctx, kind, workspace)
		if err != nil {
			return nil, err
		}
		current := strconv.FormatInt(revision, 10)
		if expected != "" && expected != current {
			return nil, errors.New("STUDIO_PAGE_STALE")
		}
		return s.studioCollectionPage(ctx, workspace, collection, current, after, limit)
	})
	if err != nil {
		return nil, err
	}
	result := value.(map[string]any)
	result["asOf"] = asOf
	return result, nil
}
func (s *Server) studioCollectionPage(ctx context.Context, workspace, collection, revision string, after *store.StudioPosition, limit int) (map[string]any, error) {
	rows, err := s.Store.StudioRows(ctx, studioCollections[collection], workspace, after, limit, studioPageBytes)
	if err != nil {
		return nil, err
	}
	items := []json.RawMessage{}
	rejected := []contracts.StudioRejectedDocument{}
	for index, raw := range rows.Items {
		if err := contracts.Validate(studioDefinitions[collection], raw); err != nil {
			// Validation errors can include document values. Expose only the
			// original storage ID and a fixed code, never the invalid body.
			rejected = append(rejected, contracts.StudioRejectedDocument{DocumentID: rows.DocumentIDs[index], Code: "STUDIO_DOCUMENT_INVALID", Revision: rows.Revisions[index]})
			continue
		}
		items = append(items, raw)
	}
	targets := make([]contracts.StudioHistoryDeletion, 0, len(rejected))
	for _, document := range rejected {
		targets = append(targets, contracts.StudioHistoryDeletion{Collection: collection, DocumentID: document.DocumentID, Revision: document.Revision})
	}
	blocked, err := s.Store.StudioHistoryBlockers(ctx, workspace, targets)
	if err != nil {
		return nil, err
	}
	for index := range rejected {
		document := &rejected[index]
		document.BlockedReason = blocked[studioCollections[collection]+":"+document.DocumentID]
		if collection == "runs" && s.Orchestrator.StudioHistoryRunActive(document.DocumentID) {
			document.BlockedReason = "STUDIO_HISTORY_RUN_ACTIVE"
		}
		if collection == "sessions" && s.Net.StudioHistorySessionRegistered(document.DocumentID) {
			document.BlockedReason = "STUDIO_HISTORY_RESOURCE_ACTIVE"
		}
		document.Deletable = document.BlockedReason == ""
	}
	result := map[string]any{"collection": collection, "revision": revision, "unchanged": false, "items": items, "rejected": rejected}
	if rows.Next != nil {
		raw, err := json.Marshal(studioCursor{workspace, collection, revision, *rows.Next})
		if err != nil {
			return nil, err
		}
		encoded := base64.RawURLEncoding.EncodeToString(raw)
		if len(encoded) > 8192 {
			return nil, errors.New("STUDIO_PAGE_ITEM_TOO_LARGE")
		}
		result["nextCursor"] = encoded
	}
	return result, nil
}
