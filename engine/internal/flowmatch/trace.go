package flowmatch

import (
	"slices"
	"sort"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/netplane"
)

// Candidates carry only the first excluding dimension per flow — never the
// declared or captured values — so the trace stays free of traffic content.
const candidateLimit = 12

// traceConditions lists the authored match dimensions that actually
// participated in the scan, in declaration order. Only dimension names are
// allowed; no values and no field names inside a dimension ever reach the
// trace.
func traceConditions(match map[string]any) []string {
	conditions := []string{}
	for _, dimension := range []string{"host", "hosts", "method", "path", "pathRegex", "query", "headers", "body"} {
		if match[dimension] != nil {
			conditions = append(conditions, dimension)
		}
	}
	return conditions
}

// Tracer records each real matching decision the scan or observation
// already made. It performs no reads, decodes, or retries of its own; callers
// report the dimension the existing matcher branch identified.
type Tracer struct {
	conditions []string
	examined   int64
	matched    int64
	uncertain  int64
	throughSeq int64
	candidates []contracts.NetworkTraceCandidate
}

func NewTracer(match map[string]any) *Tracer {
	return &Tracer{conditions: traceConditions(match), candidates: []contracts.NetworkTraceCandidate{}}
}

// Decide records the matching branch the scan or observation took. It is the
// same decisions are available to live observers and archived diagnosis.
func (t *Tracer) Decide(flow netplane.FlowSummary, outcome, dimension string) {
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
	t.candidates = Retain(t.candidates, candidate)
}

// Retain preserves the same ordered evidence budget for live scans and merged observation windows.
func Retain(candidates []contracts.NetworkTraceCandidate, candidate contracts.NetworkTraceCandidate) []contracts.NetworkTraceCandidate {
	at := sort.Search(len(candidates), func(i int) bool {
		return candidateRank(candidates[i]) > candidateRank(candidate)
	})
	if at == candidateLimit {
		return candidates
	}
	candidates = slices.Insert(candidates, at, candidate)
	if len(candidates) > candidateLimit {
		candidates = candidates[:candidateLimit]
	}
	return candidates
}

func (t *Tracer) Certain() bool {
	return t.uncertain == 0
}

// Finalize reports the candidates retained by decide: matched first, then
// uncertain, then near rejections, then far rejections, scan order inside
// each rank.
// Pass through -1 to derive the bound from the highest examined seq (clamped
// to afterSeq for an empty window); a real recorded bound is reported
// verbatim even when it is 0.
func (t *Tracer) Finalize(after, through int64, complete bool, startedAt, stoppedAt string) *contracts.NetworkTrace {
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

// candidateRank keeps matched flows first, then uncertain evidence,
// then near rejections where only a detail dimension (query, headers or body)
// excluded the flow, then rejections on head dimensions or capture faults.
func candidateRank(candidate contracts.NetworkTraceCandidate) int {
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
