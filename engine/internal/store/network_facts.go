package store

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

// ReadNetworkFlowFacts uses the existing binding index and read pool. A case
// querying its traffic must not occupy the single evidence writer connection.
func (s *Store) ReadNetworkFlowFacts(ctx context.Context, workspace, binding string, q contracts.AttemptNetFlowsParams) (contracts.NetworkFlowFacts, error) {
	result := contracts.NetworkFlowFacts{BindingID: binding, ReadAt: Now(), Complete: true, Flows: []contracts.NetworkFlowFact{}}
	limit := q.Limit
	if limit == 0 {
		limit = 100
	}
	// Parse each potentially large flow document once; do not copy headers or
	// stream manifests to Go merely to select the case's matching requests.
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT (
	 WITH projection(v) AS MATERIALIZED (SELECT json_extract(d.body,'$.method','$.url','$.status','$.ruleId','$.lifecycle','$.incomplete','$.truncated','$.error','$.ruleRevision','$.ruleSnapshotId','$.rulesHash','$.requestComplete','$.sourceLevel','$.appIdentity'))
	 SELECT CAST(json_object('flowId',i.id,'method',json_extract(v,'$[0]'),'url',json_extract(v,'$[1]'),'status',COALESCE(json_extract(v,'$[2]'),0),'ruleId',COALESCE(json_extract(v,'$[3]'),''),'lifecycle',json_extract(v,'$[4]'),
	 'incomplete',json(CASE WHEN json_extract(v,'$[5]') THEN 'true' ELSE 'false' END),
	 'truncated',json(CASE WHEN json_extract(v,'$[6]') THEN 'true' ELSE 'false' END),'error',COALESCE(json_extract(v,'$[7]'),''),
	 'ruleRevision',COALESCE(json_extract(v,'$[8]'),''),'ruleSnapshotId',COALESCE(json_extract(v,'$[9]'),''),'rulesHash',COALESCE(json_extract(v,'$[10]'),''),
	 'requestComplete',json(CASE WHEN json_extract(v,'$[11]') THEN 'true' ELSE 'false' END),
	 'sourceLevel',COALESCE(json_extract(v,'$[12]'),''),'appIdentity',COALESCE(json_extract(v,'$[13]'),'')) AS BLOB) FROM projection
	) FROM network_index i JOIN docs d ON d.kind=i.kind AND d.id=i.id AND d.workspace=i.workspace
	 WHERE i.kind='flow' AND i.workspace=? AND i.binding_id=? ORDER BY i.seq`, workspace, binding)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	bytes := 0
	for rows.Next() {
		var f contracts.NetworkFlowFact
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return result, err
		}
		if err = json.Unmarshal(raw, &f); err != nil {
			return result, err
		}
		u, err := url.Parse(f.URL)
		if err != nil {
			return result, err
		}
		if q.Host != "" && !strings.EqualFold(q.Host, u.Hostname()) || q.Path != "" && q.Path != u.Path || q.Method != "" && !strings.EqualFold(q.Method, f.Method) {
			continue
		}
		bytes += len(f.URL) + len(f.Error) + 512
		if int64(len(result.Flows)) >= limit || bytes > 4<<20 {
			result.HasMore, result.Complete = true, false
			break
		}
		if f.Lifecycle != "closed" || f.Incomplete || f.Truncated {
			result.Complete = false
		}
		result.Flows = append(result.Flows, f)
	}
	return result, rows.Err()
}
