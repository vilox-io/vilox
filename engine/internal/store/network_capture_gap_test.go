package store

import (
	"strconv"
	"strings"
	"testing"
)

func TestNetworkCaptureGapUsesWholeSourceRetirementIntervalAndExactScope(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	publish := func(ws, binding, kind, source string, retired bool) int64 {
		t.Helper()
		if err := s.Append(t.Context(), ws, kind, binding, map[string]any{"bindingId": binding, "captureSourceId": source, "captureSourceRetired": retired}); err != nil {
			t.Fatal(err)
		}
		text, err := s.Seq(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		seq, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	start := publish("w", "binding", "network.capture_gap", "opaque", false)
	check := func(ws, binding string, after, through int64, want bool) {
		t.Helper()
		actual, err := s.NetworkCaptureGap(t.Context(), ws, binding, after, through)
		if err != nil || actual != want {
			t.Fatalf("range(%d,%d] %s/%s gap=%v want=%v err=%v", after, through, ws, binding, actual, want, err)
		}
	}
	check("w", "binding", 0, start-1, false)
	check("w", "binding", start, start, true)
	check("other", "binding", 0, start, false)
	check("w", "other", 0, start, false)
	unknown := publish("w", "binding", "network.tunnel_closed", "opaque", false)
	check("w", "binding", unknown, unknown, true)
	foreign := publish("other", "binding", "network.tunnel_closed", "opaque", true)
	check("w", "binding", foreign, foreign, true)
	foreign = publish("w", "different-binding", "network.source_retired", "opaque", true)
	check("w", "binding", foreign, foreign, true)
	foreign = publish("w", "binding", "network.source_retired", "different-source", true)
	check("w", "binding", foreign, foreign, true)
	closed := publish("w", "binding", "network.tunnel_closed", "opaque", true)
	check("w", "binding", closed, closed, false)
	// The recorder may publish later; it must still reject its old frozen window.
	check("w", "binding", start, unknown, true)
	check("w", "binding", 0, closed, true)
	later := publish("w", "binding", "network.capture_gap", "different-tunnel", false)
	check("w", "binding", closed, later, true)
	check("w", "binding", closed, later-1, false)
}

func TestNetworkCaptureGapOverlappingSourcesAndUnattributedFactsRemainIncomplete(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	publish := func(kind, source string, retired any) int64 {
		t.Helper()
		if err := s.Append(t.Context(), "w", kind, "binding", map[string]any{"bindingId": "binding", "captureSourceId": source, "captureSourceRetired": retired}); err != nil {
			t.Fatal(err)
		}
		value, err := s.Seq(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		seq, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	check := func(after, through int64, want bool) {
		t.Helper()
		got, err := s.NetworkCaptureGap(t.Context(), "w", "binding", after, through)
		if err != nil || got != want {
			t.Fatalf("range(%d,%d] gap=%v want=%v err=%v", after, through, got, want, err)
		}
	}
	first := publish("network.capture_gap", "opaque-source", false)
	second := publish("network.capture_gap", "native-source", false)
	retiredFirst := publish("network.tunnel_closed", "opaque-source", true)
	check(retiredFirst, retiredFirst, true)
	notProof := publish("network.android_capture_observed", "native-source", false)
	check(notProof, notProof, true)
	notProof = publish("network.any_event", "native-source", 1)
	check(notProof, notProof, true)
	if err := s.Append(t.Context(), "w", "network.any_event", "binding", map[string]any{"bindingId": "foreign-binding", "captureSourceId": "native-source", "captureSourceRetired": true}); err != nil {
		t.Fatal(err)
	}
	notProof = publish("network.no_retirement", "native-source", false)
	check(notProof, notProof, true)
	retiredSecond := publish("network.android_capture_events", "native-source", true)
	check(retiredSecond, retiredSecond, false)
	check(first, second, true)
	check(0, retiredSecond, true)
	// Neither a new producer kind nor a source's current closure can erase
	// an unattributed fact. There is deliberately no old tunnelId fallback.
	missing := publish("network.capture_gap", "", false)
	emptyRetirement := publish("network.any_event", "", true)
	check(emptyRetirement, emptyRetirement, true)
	check(retiredSecond, missing-1, false)
	if err := s.Append(t.Context(), "w", "network.capture_gap", "missing-source-binding", map[string]any{"bindingId": "missing-source-binding"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(t.Context(), "w", "network.any_event", "missing-source-binding", map[string]any{"bindingId": "missing-source-binding", "captureSourceRetired": true}); err != nil {
		t.Fatal(err)
	}
	value, err := s.Seq(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	high, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.NetworkCaptureGap(t.Context(), "w", "missing-source-binding", high, high); err != nil || !got {
		t.Fatal("missing source identity was treated as a shared source", got, err)
	}
}

func TestNetworkCaptureGapClosingPageAndFrozenWindowSurviveSQLiteReopen(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	// The final journal page can introduce a gap and retire its source in
	// the same durable event/transaction. It affects that old window only.
	if err := s.Batch(t.Context(), []Doc{{Kind: "closure", ID: "resource", Workspace: "w", Value: map[string]any{"status": "closed", "proofRef": "actual-proof"}}}, "network.capture_gap", "binding", map[string]any{"bindingId": "binding", "captureSourceId": "native-source", "captureSourceRetired": true}); err != nil {
		t.Fatal(err)
	}
	value, err := s.Seq(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, test := range []struct {
		after, through int64
		want           bool
	}{{0, frozen, true}, {frozen, frozen, false}} {
		got, err := s.NetworkCaptureGap(t.Context(), "w", "binding", test.after, test.through)
		if err != nil || got != test.want {
			t.Fatal("SQLite reopen changed immutable source interval", test, got, err)
		}
	}
	// Current state is irrelevant to both old and new frozen ranges.
	if err := s.Put(t.Context(), "closure", "resource", "w", map[string]any{"status": "unknown"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.NetworkCaptureGap(t.Context(), "w", "binding", frozen, frozen)
	if err != nil || got {
		t.Fatal("current closure replaced the historical retirement", got, err)
	}
}

func TestNetworkCaptureGapQueryUsesBindingSubjectIndexForRetirement(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.reader(t.Context()).QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+networkCaptureGapQuery, "w", "binding", 100, 50)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(plan, "\n")
	if strings.Contains(joined, "SCAN g") || strings.Contains(joined, "SCAN c") || !strings.Contains(joined, "SEARCH c USING INDEX events_trace_subject") {
		t.Fatal("capture intervals scanned unrelated event history", joined)
	}
}
