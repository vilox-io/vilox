package network

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestCommittedHistoryPagesExcludeBodiesAndDoNotWaitForPendingRequests(t *testing.T) {
	e, _, err := OpenEvidenceStore(filepath.Join(t.TempDir(), "flows.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "c"} {
		e.reserve(Flow{ID: id, ClientAddress: "192.0.2.1", RequestBytes: []byte("private body"), RequestJSON: json.RawMessage(`{"private":true}`)}, "")()
	}
	pending := e.reserve(Flow{ID: "unsettled", ClientAddress: "192.0.2.1"}, "")
	defer func() { pending(); e.close() }()
	// A later commit is visible even when an earlier request is still pending.
	e.reserve(Flow{ID: "d", ClientAddress: "192.0.2.1"}, "")()
	started := time.Now()
	page, err := e.historyPage("", 2)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(started) > time.Second {
		t.Fatal("history page waited for an unrelated unfinished request")
	}
	flows := page["flows"].([]Flow)
	if len(flows) != 2 || flows[0].ID != "a" || page["nextCursor"] != "b" || page["pendingWrites"] != uint64(1) || page["live"] != true {
		t.Fatalf("wrong live page: %#v", page)
	}
	for _, f := range flows {
		if len(f.RequestBytes) > 0 || len(f.RequestJSON) > 0 {
			t.Fatal("history index exposed a request body")
		}
	}
	last, err := e.historyPage("b", 2)
	if err != nil || len(last["flows"].([]Flow)) != 2 || last["nextCursor"] != "" || last["pendingWrites"] != uint64(1) {
		t.Fatalf("wrong suffix: %#v %v", last, err)
	}
	for _, limit := range []int{0, 201} {
		if _, err := e.historyPage("", limit); err == nil {
			t.Fatal("invalid page accepted")
		}
	}
}
