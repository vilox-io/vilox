package orchestrator

import (
	"slices"
	"sort"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/netplane"
)

// Candidates carry only the first excluding dimension per flow — never the
// declared or captured values — so the trace stays free of traffic content.
const networkTraceCandidateLimit = 12

// networkTraceConditions lists the authored match dimensions that actually
// participated in the scan, in declaration order. Only dimension names are
// allowed; no values and no field names inside a dimension ever reach the
// trace.
func networkTraceConditions(match map[string]any) []string {
	conditions := []string{}
	for _, dimension := range []string{"host", "hosts", "method", "path", "pathRegex", "query", "headers", "body"} {
		if match[dimension] != nil {
			conditions = append(conditions, dimension)
		}
	}
	return conditions
}

// networkTracer records each real matching decision the scan or observation
// already made. It performs no reads, decodes, or retries of its own; callers
// report the dimension the existing matcher branch identified.
type networkTracer struct {
	conditions []string
	examined   int64
	matched    int64
	uncertain  int64
	throughSeq int64
	candidates []contracts.NetworkTraceCandidate
}

func newNetworkTracer(match map[string]any) *networkTracer {
	return &networkTracer{conditions: networkTraceConditions(match), candidates: []contracts.NetworkTraceCandidate{}}
}

func (t *networkTracer) decide(flow netplane.FlowSummary, outcome, dimension string) {
	if t == nil {
		return
	}
	t.examined++
	if flow.Seq > t.throughSeq {
		t.throughSeq = flow.Seq
	}
	switch outcome {
	case "matched":
		t.matched++
	case "uncertain":
		t.uncertain++
	}
	// Candidates stay in decision order bounded by the cap: insertion after
	// all same-rank entries keeps scan order inside each rank, and the
	// truncation drops the worst-ranked newest entry when the cap is full.
	candidate := contracts.NetworkTraceCandidate{FlowID: flow.FlowID, Outcome: outcome, Dimension: dimension, Error: flow.Error}
	t.retain(candidate)
}

func (t *networkTracer) retain(candidate contracts.NetworkTraceCandidate) {
	at := sort.Search(len(t.candidates), func(i int) bool {
		return networkCandidateRank(t.candidates[i]) > networkCandidateRank(candidate)
	})
	if at == networkTraceCandidateLimit {
		return
	}
	t.candidates = slices.Insert(t.candidates, at, candidate)
	if len(t.candidates) > networkTraceCandidateLimit {
		t.candidates = t.candidates[:networkTraceCandidateLimit]
	}
}

// finalize reports the candidates retained by decide: matched first, then
// uncertain, then near rejections, then far rejections, scan order inside
// each rank.
// Pass through -1 to derive the bound from the highest examined seq (clamped
// to afterSeq for an empty window); a real recorded bound is reported
// verbatim even when it is 0.
func (t *networkTracer) finalize(after, through int64, complete bool, startedAt, stoppedAt string) *contracts.NetworkTrace {
	if through < 0 {
		through = t.throughSeq
		if through < after {
			through = after
		}
	}
	return &contracts.NetworkTrace{
		Conditions: t.conditions,
		AfterSeq:   after,
		ThroughSeq: through,
		Examined:   t.examined,
		Matched:    t.matched,
		Uncertain:  t.uncertain,
		Complete:   complete,
		Candidates: append([]contracts.NetworkTraceCandidate{}, t.candidates...),
		StartedAt:  startedAt,
		StoppedAt:  stoppedAt,
	}
}

// networkCandidateRank keeps matched flows first, then uncertain evidence,
// then near rejections where only a detail dimension (query, headers or body)
// excluded the flow, then rejections on head dimensions or capture faults.
func networkCandidateRank(candidate contracts.NetworkTraceCandidate) int {
	switch candidate.Outcome {
	case "matched":
		return 0
	case "uncertain":
		return 1
	}
	switch candidate.Dimension {
	case "query", "headers", "body":
		return 2
	}
	return 3
}
