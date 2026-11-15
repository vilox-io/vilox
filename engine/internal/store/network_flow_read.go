package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

// List projection runs inside SQLite: a large accepted header document must not
// enter the process merely to display a row or block its adjacent traffic.
func flowSummarySQL(source string) string {
	fields := []string{"flowId", "sessionId", "bindingId", "deviceId", "generation", "status", "sourceLevel", "at", "protocol", "grpc", "lifecycle", "incomplete", "truncated", "exchangeRef", "streamChunkCount", "url", "method", "ruleId", "hostRouteSource", "explicitProxySource"}
	paths, pairs := []string{}, []string{}
	for index, field := range fields {
		paths = append(paths, "'$."+field+"'")
		value := "json_extract(v,'$[" + fmt.Sprint(index) + "]')"
		switch field {
		case "url", "method", "ruleId":
			bound := 2048
			if field == "method" {
				bound = 128
			}
			if field == "ruleId" {
				bound = 200
			}
			pairs = append(pairs, "'"+field+"Preview',COALESCE(substr("+value+",1,"+fmt.Sprint(bound)+"),'')", "'"+field+"Truncated',json(CASE WHEN length("+value+")>"+fmt.Sprint(bound)+" THEN 'true' ELSE 'false' END)")
		case "grpc", "incomplete", "truncated":
			pairs = append(pairs, "'"+field+"',json(CASE WHEN "+value+" THEN 'true' ELSE 'false' END)")
		case "hostRouteSource", "explicitProxySource":
			pairs = append(pairs, "'"+field+"',json("+value+")")
		default:
			pairs = append(pairs, "'"+field+"',"+value)
		}
	}
	// Materializing only the selected values makes SQLite parse the potentially
	// 128MiB source once, rather than once per DTO field. The full source is not
	// copied to the driver or retained as a second durable owner.
	return "(WITH projection(v) AS MATERIALIZED (SELECT json_extract(" + source + "," + strings.Join(paths, ",") + ")) SELECT CAST(json_object(" + strings.Join(pairs, ",") + ") AS BLOB) FROM projection)"
}

type NetworkFlowReadResult struct {
	Summary                                  contracts.NetworkFlowSummary
	Revision, Total, BaseOffset, SourceTotal int64
	Bytes                                    []byte
	StreamEvidenceRefs                       []string
}

// ReadNetworkFlow reads the same canonical source for identity and bytes in
// one SQLite statement. It never materializes full metadata in Go. A snapshot
// member always comes from that snapshot; live traffic is not a fallback.
func (s *Store) ReadNetworkFlow(ctx context.Context, workspace, flowID, snapshotID string, revision, offset int64, payload bool) (NetworkFlowReadResult, error) {
	var result NetworkFlowReadResult
	if workspace == "" || flowID == "" || offset < 0 || revision < 0 {
		return result, errors.New("NETWORK_FLOW_READ_INVALID")
	}
	source := "SELECT revision,body AS payload,0 AS base_offset,length(body) AS source_total,1 AS member_count FROM docs WHERE kind='flow' AND workspace=? AND id=?"
	args := []any{workspace, flowID}
	if snapshotID != "" {
		source = "SELECT d.revision,CAST(j.value AS BLOB) AS payload,instr(CAST(d.body AS BLOB),CAST(j.value AS BLOB))-1 AS base_offset,length(d.body) AS source_total,(SELECT COUNT(*) FROM json_each(d.body,'$.flows') m WHERE json_extract(m.value,'$.flowId')=?) AS member_count FROM docs d,json_each(d.body,'$.flows') j WHERE d.kind='manual_network_snapshot' AND d.workspace=? AND d.id=? AND json_extract(j.value,'$.flowId')=? AND json_extract(j.value,'$.sessionId')=json_extract(d.body,'$.sessionId') AND json_extract(j.value,'$.bindingId')=json_extract(d.body,'$.bindingId') AND json_extract(j.value,'$.deviceId') IS json_extract(d.body,'$.deviceId')"
		args = []any{flowID, workspace, snapshotID, flowID}
	}
	chunk := "NULL"
	if payload {
		chunk = "CASE WHEN length(payload)<=? THEN substr(payload,?,?) ELSE NULL END"
		args = append(args, contracts.MaxNetworkMetadataBytes, offset+1, contracts.NetworkMetadataChunkBytes)
	}
	var summary, refs []byte
	var members int64
	err := s.reader(ctx).QueryRowContext(ctx, "WITH source AS ("+source+") SELECT revision,length(payload),base_offset,source_total,member_count,"+flowSummarySQL("payload")+",CAST(COALESCE(json_extract(payload,'$.streamEvidenceRefs'),'[]') AS BLOB),"+chunk+" FROM source", args...).Scan(&result.Revision, &result.Total, &result.BaseOffset, &result.SourceTotal, &members, &summary, &refs, &result.Bytes)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrNotFound
	}
	if err != nil {
		return result, err
	}
	if revision != 0 && revision != result.Revision {
		return result, errors.New("NETWORK_FLOW_SOURCE_CHANGED")
	}
	if members != 1 {
		return result, errors.New("NETWORK_SNAPSHOT_MEMBER_NOT_UNIQUE")
	}
	if result.BaseOffset < 0 || result.BaseOffset > result.SourceTotal || result.Total > result.SourceTotal-result.BaseOffset {
		return result, errors.New("NETWORK_SNAPSHOT_MEMBER_SPAN_INVALID")
	}
	if result.Total < 1 || result.Total > contracts.MaxNetworkMetadataBytes || offset >= result.Total {
		return result, errors.New("NETWORK_FLOW_METADATA_BOUND_EXCEEDED")
	}
	if err = json.Unmarshal(summary, &result.Summary); err != nil {
		return result, err
	}
	if err = json.Unmarshal(refs, &result.StreamEvidenceRefs); err != nil {
		return result, err
	}
	if result.Summary.FlowID != flowID || result.Summary.SessionID == "" || result.Summary.BindingID == "" || result.Summary.Generation == "" || len(result.StreamEvidenceRefs) > contracts.MaxNetworkStreamChunks {
		return result, errors.New("NETWORK_FLOW_LINEAGE_INVALID")
	}
	if payload && len(result.Bytes) != int(min(int64(contracts.NetworkMetadataChunkBytes), result.Total-offset)) {
		return result, errors.New("NETWORK_FLOW_CHUNK_INVALID")
	}
	return result, nil
}

// ReadNetworkFlowSpan accepts only a server-authenticated span from FlowRead.
// It verifies the canonical source revision and byte bounds without reparsing
// the large JSON source. No full metadata enters Go and no payload is cached.
func (s *Store) ReadNetworkFlowSpan(ctx context.Context, workspace, flowID, snapshotID string, revision, baseOffset, sourceTotal, total, offset int64) ([]byte, error) {
	if workspace == "" || flowID == "" || revision < 1 || baseOffset < 0 || total < 1 || total > contracts.MaxNetworkMetadataBytes || offset < 1 || offset >= total {
		return nil, errors.New("NETWORK_FLOW_CURSOR_INVALID")
	}
	kind, id := "flow", flowID
	if snapshotID != "" {
		kind, id = "manual_network_snapshot", snapshotID
	} else if baseOffset != 0 {
		return nil, errors.New("NETWORK_FLOW_CURSOR_INVALID")
	}
	var actual, size int64
	var body []byte
	err := s.reader(ctx).QueryRowContext(ctx, "SELECT revision,length(body),substr(body,?,?) FROM docs WHERE kind=? AND id=? AND workspace=?", baseOffset+offset+1, min(int64(contracts.NetworkMetadataChunkBytes), total-offset), kind, id, workspace).Scan(&actual, &size, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if actual != revision || sourceTotal != size {
		return nil, errors.New("NETWORK_FLOW_SOURCE_CHANGED")
	}
	if baseOffset > size || total > size-baseOffset || snapshotID == "" && total != size || len(body) != int(min(int64(contracts.NetworkMetadataChunkBytes), total-offset)) {
		return nil, errors.New("NETWORK_FLOW_SOURCE_CHANGED")
	}
	return body, nil
}
