package store

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

type StudioResourceRows struct {
	Items    []contracts.StudioResourceDocument
	Rejected []contracts.StudioRejectedResource
	Next     *StudioPosition
}

// Resource inventory follows canonical closures directly. Closed and unresolved
// facts stay discoverable after their Run/history is removed; no owner join can
// hide an orphan. Reuse the existing canonical kind/workspace/created key index.
func (s *Store) StudioResourceRows(ctx context.Context, workspace string, after *StudioPosition, limit, maxBytes int) (StudioResourceRows, error) {
	result := StudioResourceRows{Items: []contracts.StudioResourceDocument{}, Rejected: []contracts.StudioRejectedResource{}}
	if workspace == "" || limit < 1 || limit > 100 || maxBytes < 4096 {
		return result, errors.New("STUDIO_RESOURCES_SCOPE_INVALID")
	}
	const overhead = 16 << 10
	query := `SELECT created,id,revision,length(body),CASE WHEN length(body)<=? THEN body ELSE NULL END FROM docs INDEXED BY docs_studio_page WHERE kind='closure' AND workspace=?`
	args := []any{maxBytes - overhead, workspace}
	if after != nil {
		if after.Created == "" || after.ID == "" {
			return result, errors.New("STUDIO_RESOURCES_CURSOR_INVALID")
		}
		query += ` AND (created,id)<(?,?)`
		args = append(args, after.Created, after.ID)
	}
	query += ` ORDER BY created DESC,id DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.reader(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	used := overhead
	var previous StudioPosition
	for rows.Next() {
		var position StudioPosition
		var revision int64
		var size int
		var raw []byte
		if err = rows.Scan(&position.Created, &position.ID, &revision, &size, &raw); err != nil {
			return result, err
		}
		if len(result.Items)+len(result.Rejected) == limit {
			result.Next = &previous
			break
		}
		if size > maxBytes-overhead {
			if len(result.Items)+len(result.Rejected) == 0 {
				return result, errors.New("STUDIO_RESOURCES_ITEM_TOO_LARGE")
			}
			result.Next = &previous
			break
		}
		// Validate original JSON bytes, not a []byte value (which json.Marshal
		// would encode as a base64 string). Invalid rows remain explicit page
		// entries without decoding legacy fields or inventing ResourceClosure.
		code := ""
		var resource contracts.ResourceClosure
		if contracts.Validate("ResourceClosure", json.RawMessage(raw)) != nil {
			code = "STUDIO_RESOURCE_SCHEMA_INVALID"
		} else if contracts.DecodeJSON(raw, &resource) != nil {
			code = "STUDIO_RESOURCE_DECODE_INVALID"
		} else if resource.ResourceID != position.ID {
			code = "STUDIO_RESOURCE_IDENTITY_MISMATCH"
		}
		item := contracts.StudioResourceDocument{DocumentID: position.ID, Revision: revision, BodySha256: digest.Hash(raw), Resource: resource}
		rejected := contracts.StudioRejectedResource{DocumentID: position.ID, Revision: revision, BodySha256: item.BodySha256, Code: code}
		var value any = item
		if code != "" {
			value = rejected
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return result, err
		}

		if len(encoded) > maxBytes-overhead {
			if len(result.Items)+len(result.Rejected) == 0 {
				return result, errors.New("STUDIO_RESOURCES_ITEM_TOO_LARGE")
			}
			result.Next = &previous
			break
		}
		if used+len(encoded)+1 > maxBytes {
			result.Next = &previous
			break
		}
		if code != "" {
			result.Rejected = append(result.Rejected, rejected)
		} else {
			result.Items = append(result.Items, item)
		}
		used += len(encoded) + 1
		previous = position
	}
	return result, rows.Err()
}
