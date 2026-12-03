package netplane

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

type pageCursor struct {
	Kind, Workspace, Scope, ID string
	After, High, Revision      int64
}

func readCursor(raw, kind, workspace, scope, id string) (pageCursor, error) {
	c := pageCursor{Kind: kind, Workspace: workspace, Scope: scope, ID: id}
	if raw == "" {
		return c, nil
	}
	if len(raw) > 4096 {
		return c, errors.New("NETWORK_CURSOR_INVALID")
	}
	body, err := base64.RawURLEncoding.DecodeString(raw)
	var decoded pageCursor
	if err != nil || contracts.DecodeJSON(body, &decoded) != nil || decoded.Kind != kind || decoded.Workspace != workspace || decoded.Scope != scope || decoded.ID != id || decoded.After < 0 || decoded.High < decoded.After || decoded.Revision < 0 {
		return c, errors.New("NETWORK_CURSOR_INVALID")
	}
	return decoded, nil
}

func nextCursor(c pageCursor, rows []store.NetworkRow, high int64, more bool) string {
	if !more || len(rows) == 0 {
		return ""
	}
	c.After, c.High = rows[len(rows)-1].Sequence, high
	body, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(body)
}

func pageLimit(limit int) (int, error) {
	if limit == 0 {
		return 50, nil
	}
	if limit < 1 || limit > 100 {
		return 0, errors.New("NETWORK_PAGE_INVALID")
	}
	return limit, nil
}

func boundedNetworkRows[T any](flows []T, rows []store.NetworkRow, more bool) ([]T, []store.NetworkRow, bool, error) {
	used := 4096
	for index, flow := range flows {
		encoded, err := json.Marshal(flow)
		if err != nil {
			return nil, nil, false, err
		}
		if len(encoded)+256 > contracts.MaxNetworkPageBytes-4096 {
			return nil, nil, false, errors.New("NETWORK_PAGE_ITEM_TOO_LARGE")
		}
		if used+len(encoded)+256 > contracts.MaxNetworkPageBytes {
			return flows[:index], rows[:index], true, nil
		}
		used += len(encoded) + 256
	}
	return flows, rows, more, nil
}

func (n *Netplane) FlowPage(ctx context.Context, workspace, sessionID, bindingID, cursor string, limit int) (contracts.NetworkFlowPage, error) {
	result := contracts.NetworkFlowPage{Flows: []contracts.NetworkFlowSummary{}}
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		return result, err
	}
	scope, id := "session", sessionID
	if bindingID != "" {
		var binding contracts.Binding
		if _, err := n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &binding); err != nil {
			return result, err
		}
		if binding.SessionID != sessionID || binding.DeviceID != session.DeviceID {
			return result, errors.New("NETWORK_BINDING_SESSION_MISMATCH")
		}
		scope, id = "binding", bindingID
	}
	c, err := readCursor(cursor, "flow", workspace, scope, id)
	if err != nil {
		return result, err
	}
	limit, err = pageLimit(limit)
	if err != nil {
		return result, err
	}
	rows, high, more, err := n.DB.NetworkRows(ctx, "flow", workspace, scope, id, c.After, c.High, limit, true, nil)
	if err != nil {
		return result, err
	}
	for _, row := range rows {
		var flow contracts.NetworkFlowSummary
		if err := contracts.DecodeJSON(row.Body, &flow); err != nil {
			return result, err
		}
		if flow.SessionID != sessionID || flow.DeviceID != session.DeviceID || bindingID != "" && flow.BindingID != bindingID {
			return result, errors.New("NETWORK_FLOW_LINEAGE_INVALID")
		}
		result.Flows = append(result.Flows, flow)
	}
	result.Flows, rows, more, err = boundedNetworkRows(result.Flows, rows, more)
	if err != nil {
		return result, err
	}
	result.HighWatermark, result.NextCursor = strconv.FormatInt(high, 10), nextCursor(c, rows, high, more)
	return result, err
}

func (n *Netplane) FlowPageWithText(ctx context.Context, workspace, sessionID, bindingID, cursor string, limit int, text string) (contracts.NetworkFlowPage, error) {
	if text == "" {
		return n.FlowPage(ctx, workspace, sessionID, bindingID, cursor, limit)
	}
	result := contracts.NetworkFlowPage{Flows: []contracts.NetworkFlowSummary{}}
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		return result, err
	}
	scope, id := "session", sessionID
	if bindingID != "" {
		var binding contracts.Binding
		if _, err := n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &binding); err != nil {
			return result, err
		}
		if binding.SessionID != sessionID || binding.DeviceID != session.DeviceID {
			return result, errors.New("NETWORK_BINDING_SESSION_MISMATCH")
		}
		scope, id = "binding", bindingID
	}
	c, err := readCursor(cursor, "flow", workspace, scope, id)
	if err != nil {
		return result, err
	}
	limit, err = pageLimit(limit)
	if err != nil {
		return result, err
	}
	needle := strings.ToLower(text)
	high := c.High
	after := c.After
	flows := []contracts.NetworkFlowSummary{}
	rows := []store.NetworkRow{}
	for {
		batch, boundary, more, err := n.DB.NetworkRows(ctx, "flow", workspace, scope, id, after, high, 100, false, nil)
		if err != nil {
			return result, err
		}
		if high == 0 {
			high = boundary
		}
		if len(batch) == 0 {
			break
		}
		for _, row := range batch {
			after = row.Sequence
			var flow contracts.Flow
			if err := contracts.DecodeJSON(row.Body, &flow); err != nil {
				return result, err
			}
			if flow.SessionID != sessionID || flow.DeviceID != session.DeviceID || bindingID != "" && flow.BindingID != bindingID {
				return result, errors.New("NETWORK_FLOW_LINEAGE_INVALID")
			}
			matched, err := n.flowContainsText(ctx, workspace, flow, needle)
			if err != nil {
				return result, err
			}
			if !matched {
				continue
			}
			read, err := n.DB.ReadNetworkFlow(ctx, workspace, flow.FlowID, "", 0, 0, false)
			if err != nil {
				return result, err
			}
			flows = append(flows, read.Summary)
			rows = append(rows, row)
			if len(flows) == limit {
				break
			}
		}
		if len(flows) == limit || !more {
			break
		}
	}
	more := len(flows) == limit
	flows, rows, truncated, err := boundedNetworkRows(flows, rows, more)
	if err != nil {
		return result, err
	}
	if truncated {
		more = true
	}
	if len(rows) > 0 {
		after = rows[len(rows)-1].Sequence
	}
	c.After = after
	result.Flows = flows
	result.HighWatermark, result.NextCursor = strconv.FormatInt(high, 10), nextCursor(c, rows, high, more)
	return result, nil
}

func (n *Netplane) flowContainsText(ctx context.Context, workspace string, flow contracts.Flow, needle string) (bool, error) {
	if strings.Contains(strings.ToLower(flow.URL), needle) {
		return true, nil
	}
	groups := [][]string{
		{flow.RequestDecodedBodyRef, flow.RequestBodyRef},
		{flow.ResponseDecodedBodyRef, flow.ResponseBodyRef},
		{flow.ForwardedRequestBodyRef},
		{flow.DeliveredResponseBodyRef},
	}
	for _, refs := range groups {
		for _, ref := range refs {
			if ref == "" {
				continue
			}
			body, _, release, err := n.Evidence.ReadOwned(ctx, ref, workspace)
			if err != nil {
				return false, err
			}
			matched := textBody(body) && strings.Contains(strings.ToLower(string(body)), needle)
			release()
			if matched {
				return true, nil
			}
			break
		}
	}
	return false, nil
}

func textBody(body []byte) bool {
	return len(body) > 0 && utf8.Valid(body) && !bytes.ContainsRune(body, '\x00')
}

func (n *Netplane) SnapshotSummary(ctx context.Context, workspace, id string) (contracts.NetworkSnapshotSummary, error) {
	row, err := n.DB.NetworkSnapshotSummary(ctx, workspace, id)
	if err != nil {
		return contracts.NetworkSnapshotSummary{}, err
	}
	var summary contracts.NetworkSnapshotSummary
	err = contracts.DecodeJSON(row.Body, &summary)
	summary.Revision = strconv.FormatInt(row.Revision, 10)
	if err == nil && (summary.SnapshotID != id || summary.WorkspaceID != workspace) {
		err = errors.New("NETWORK_SNAPSHOT_LINEAGE_INVALID")
	}
	return summary, err
}

func (n *Netplane) SnapshotPage(ctx context.Context, workspace, sessionID, cursor string, limit int) (contracts.NetworkSnapshotPage, error) {
	result := contracts.NetworkSnapshotPage{Snapshots: []contracts.NetworkSnapshotSummary{}}
	scope := "workspace"
	if sessionID != "" {
		scope = "session"
		var session Session
		if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
			return result, err
		}
	}
	c, err := readCursor(cursor, "snapshot", workspace, scope, sessionID)
	if err != nil {
		return result, err
	}
	limit, err = pageLimit(limit)
	if err != nil {
		return result, err
	}
	rows, high, more, err := n.DB.NetworkRows(ctx, "manual_network_snapshot", workspace, scope, sessionID, c.After, c.High, limit, false, nil)
	if err != nil {
		return result, err
	}
	for _, row := range rows {
		var summary contracts.NetworkSnapshotSummary
		if err := contracts.DecodeJSON(row.Body, &summary); err != nil {
			return result, err
		}
		summary.Revision = strconv.FormatInt(row.Revision, 10)
		result.Snapshots = append(result.Snapshots, summary)
	}
	result.HighWatermark, result.NextCursor = strconv.FormatInt(high, 10), nextCursor(c, rows, high, more)
	return result, nil
}

func (n *Netplane) SnapshotFlowPage(ctx context.Context, workspace, snapshotID, cursor string, limit int) (contracts.NetworkFlowPage, error) {
	result := contracts.NetworkFlowPage{Flows: []contracts.NetworkFlowSummary{}}
	c, err := readCursor(cursor, "snapshot-flow", workspace, "snapshot", snapshotID)
	if err != nil {
		return result, err
	}
	limit, err = pageLimit(limit)
	if err != nil {
		return result, err
	}
	rows, revision, count, more, err := n.DB.SnapshotRows(ctx, workspace, snapshotID, c.Revision, c.After, limit, true)
	if err != nil {
		return result, err
	}
	saved, err := n.SnapshotSummary(ctx, workspace, snapshotID)
	if err != nil {
		return result, err
	}
	for _, row := range rows {
		var flow contracts.NetworkFlowSummary
		if err := contracts.DecodeJSON(row.Body, &flow); err != nil {
			return result, err
		}
		if flow.SessionID != saved.SessionID || flow.BindingID != saved.BindingID || flow.DeviceID != saved.DeviceID {
			return result, errors.New("NETWORK_FLOW_LINEAGE_INVALID")
		}
		result.Flows = append(result.Flows, flow)
	}
	result.Flows, rows, more, err = boundedNetworkRows(result.Flows, rows, more)
	if err != nil {
		return result, err
	}
	c.Revision = revision
	result.HighWatermark, result.NextCursor = strconv.FormatInt(count, 10), nextCursor(c, rows, count, more)
	return result, err
}

// StreamPage only enumerates already committed evidence. Snapshot membership is
// intersected with the frozen member refs, never with later live publication.
func (n *Netplane) StreamPage(ctx context.Context, workspace, flowID, snapshotID, cursor string, limit int) (contracts.NetworkStreamPage, error) {
	result := contracts.NetworkStreamPage{Chunks: []contracts.NetworkStreamChunk{}}
	source, err := n.DB.ReadNetworkFlow(ctx, workspace, flowID, snapshotID, 0, 0, false)
	if err != nil {
		return result, err
	}
	flow := source.Summary
	if flow.Lifecycle != "open" && flow.Lifecycle != "closed" && flow.Lifecycle != "interrupted" {
		return result, errors.New("NETWORK_FLOW_LIFECYCLE_INVALID")
	}
	scope, id := "flow", flowID
	if snapshotID != "" {
		scope, id = "snapshot-stream", snapshotID+"/"+flowID
	}
	c, err := readCursor(cursor, "stream", workspace, scope, id)
	if err != nil {
		return result, err
	}
	limit, err = pageLimit(limit)
	if err != nil {
		return result, err
	}
	var refs []string
	if snapshotID != "" {
		refs = append([]string{}, source.StreamEvidenceRefs...)
	}
	rows, high, more, err := n.DB.NetworkRows(ctx, "network_stream_chunk", workspace, "flow", flowID, c.After, c.High, limit, false, refs)
	if err != nil {
		return result, err
	}
	for _, row := range rows {
		var chunk contracts.NetworkStreamChunk
		if err = contracts.DecodeJSON(row.Body, &chunk); err != nil {
			return result, err
		}
		if chunk.FlowID != flowID || chunk.SessionID != flow.SessionID || chunk.BindingID != flow.BindingID || chunk.DeviceID != flow.DeviceID {
			return result, errors.New("NETWORK_STREAM_LINEAGE_INVALID")
		}
		result.Chunks = append(result.Chunks, chunk)
	}
	if snapshotID != "" {
		c.Revision = source.Revision
	}
	result.Chunks, rows, more, err = boundedNetworkRows(result.Chunks, rows, more)
	if err != nil {
		return result, err
	}
	result.HighWatermark, result.NextCursor = strconv.FormatInt(high, 10), nextCursor(c, rows, high, more)
	result.Lifecycle, result.Truncated = flow.Lifecycle, flow.Truncated
	return result, nil
}

// Signed cursors are process-local read capabilities, not stored credentials.
// Restart requires a fresh first chunk, while durable source bytes stay intact.
type flowReadCursor struct {
	Workspace, FlowID, SnapshotID, SessionID, BindingID, DeviceID, Generation string
	Revision, Offset, Total, BaseOffset, SourceTotal                          int64
}

func (n *Netplane) signFlowCursor(c flowReadCursor) string {
	body, _ := json.Marshal(c)
	mac := hmac.New(sha256.New, n.cursorKey[:])
	mac.Write(body)
	return base64.RawURLEncoding.EncodeToString(body) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (n *Netplane) parseFlowCursor(cursor string, c *flowReadCursor) error {
	parts := strings.Split(cursor, ".")
	if len(cursor) > 4096 || len(parts) != 2 {
		return errors.New("NETWORK_FLOW_CURSOR_INVALID")
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return errors.New("NETWORK_FLOW_CURSOR_INVALID")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return errors.New("NETWORK_FLOW_CURSOR_INVALID")
	}
	mac := hmac.New(sha256.New, n.cursorKey[:])
	mac.Write(body)
	if !hmac.Equal(signature, mac.Sum(nil)) || contracts.DecodeJSON(body, c) != nil {
		return errors.New("NETWORK_FLOW_CURSOR_INVALID")
	}
	return nil
}
func (n *Netplane) FlowRead(ctx context.Context, workspace, flowID, snapshotID, cursor string) (contracts.NetworkFlowRead, error) {
	result := contracts.NetworkFlowRead{}
	c := flowReadCursor{Workspace: workspace, FlowID: flowID, SnapshotID: snapshotID}
	var data []byte
	if cursor != "" {
		if n.parseFlowCursor(cursor, &c) != nil || c.Workspace != workspace || c.FlowID != flowID || c.SnapshotID != snapshotID || c.Revision < 1 || c.Offset < 1 || c.Total < 1 || c.Total > contracts.MaxNetworkMetadataBytes || c.Offset >= c.Total || c.SessionID == "" || c.BindingID == "" || c.Generation == "" {
			return result, errors.New("NETWORK_FLOW_CURSOR_INVALID")
		}
		var err error
		data, err = n.DB.ReadNetworkFlowSpan(ctx, workspace, flowID, snapshotID, c.Revision, c.BaseOffset, c.SourceTotal, c.Total, c.Offset)
		if err != nil {
			return result, err
		}
	} else {
		source, err := n.DB.ReadNetworkFlow(ctx, workspace, flowID, snapshotID, 0, 0, true)
		if err != nil {
			return result, err
		}
		f := source.Summary
		c.Revision, c.Total, c.BaseOffset, c.SourceTotal = source.Revision, source.Total, source.BaseOffset, source.SourceTotal
		c.SessionID, c.BindingID, c.DeviceID, c.Generation = f.SessionID, f.BindingID, f.DeviceID, f.Generation
		data = source.Bytes
	}
	result = contracts.NetworkFlowRead{WorkspaceID: workspace, FlowID: flowID, SessionID: c.SessionID, BindingID: c.BindingID, DeviceID: c.DeviceID, Generation: c.Generation, SourceKind: "flow", SourceID: flowID, Revision: strconv.FormatInt(c.Revision, 10), Offset: strconv.FormatInt(c.Offset, 10), Total: strconv.FormatInt(c.Total, 10), Base64: base64.StdEncoding.EncodeToString(data)}
	if snapshotID != "" {
		result.SourceKind, result.SourceID = "snapshot", snapshotID
	}
	if next := c.Offset + int64(len(data)); next < c.Total {
		c.Offset = next
		result.NextCursor = n.signFlowCursor(c)
	}
	return result, nil
}
