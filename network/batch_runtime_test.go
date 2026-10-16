package network

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestPreparedBatchActivationReceiptsAndRepeatedScenarioWindows(t *testing.T) {
	s, client := testService(t)
	for i := 0; i < 50; i++ {
		scene := Scene{ID: fmt.Sprintf("preset_%d", i), ProfileID: "core", Rules: []Rule{{ID: "search", Host: "fixture.invalid", Path: "/search", Method: "GET", Protocol: "json", Body: json.RawMessage(fmt.Sprintf(`{"preset":%d}`, i))}}}
		if err := s.PrepareScene(scene); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Snapshot()["flows"].([]Flow); len(got) != 0 {
		t.Fatal("preparation dispatched traffic")
	}
	if err := s.PrepareScene(Scene{ID: "preset_0", ProfileID: "core"}); err == nil {
		t.Fatal("overwrote immutable preset")
	}
	var previous ActivationReceipt
	for _, i := range []int{0, 49, 0, 0} {
		ack, err := s.ActivatePreparedForClient("127.0.0.1", fmt.Sprintf("preset_%d", i))
		if err != nil {
			t.Fatal(err)
		}
		if ack.ScopeGeneration <= previous.ScopeGeneration || ack.ConfigurationRevision <= previous.ConfigurationRevision {
			t.Fatal("activation receipt did not advance")
		}
		if got := string(readMockResponse(t, client, "https://fixture.invalid/search")); got != fmt.Sprintf(`{"preset":%d}`, i) {
			t.Fatal(got)
		}
		snapshot, err := s.SnapshotForClient("127.0.0.1", true)
		if err != nil {
			t.Fatal(err)
		}
		flows := snapshot["flows"].([]Flow)
		if len(flows) != 1 || flows[0].ScopeGeneration != ack.ScopeGeneration || flows[0].CaptureGeneration != ack.CaptureGeneration || flows[0].ConfigurationRevision != ack.ConfigurationRevision {
			t.Fatalf("old attempt entered current evidence: %#v", snapshot)
		}
		previous = ack
	}
	if _, err := s.ActivatePreparedForClient("127.0.0.1", "missing"); err == nil {
		t.Fatal("missing preset activated")
	}
	snapshot, _ := s.SnapshotForClient("127.0.0.1", true)
	if snapshot["scopeGeneration"] != previous.ScopeGeneration {
		t.Fatal("failed activation changed the window")
	}
	history, err := s.SnapshotHistory("127.0.0.1")
	if err != nil || len(history["flows"].([]Flow)) != 4 {
		t.Fatal("history discarded", err)
	}
}
