package workersup

import (
	"encoding/json"
	"os"
	"testing"
)

func TestSnapshotHashMatchesSharedTypeScriptGolden(t *testing.T) {
	raw, err := os.ReadFile("../../../worker/test/snapshot-hash.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Value     json.RawMessage
		Canonical string
		Hash      string
	}
	if err = json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	got, err := SnapshotHash(golden.Value)
	if err != nil || got != golden.Hash || Hash([]byte(golden.Canonical)) != got {
		t.Fatal(got, golden.Hash, err)
	}
	var reordered map[string]any
	if err = json.Unmarshal(golden.Value, &reordered); err != nil {
		t.Fatal(err)
	}
	reordered["hash"] = "another claim"
	again, _ := json.Marshal(reordered)
	if got, err := SnapshotHash(again); err != nil || got != golden.Hash {
		t.Fatal(got, err)
	}
}

func TestSnapshotHashRejectsValuesTypeScriptCannotHash(t *testing.T) {
	for _, raw := range []string{`{"x":9007199254740992}`, `{"x":1e999}`, `{"x":"\ud800"}`, `{"x":"\udfff"}`, `{"x":1} {"y":2}`} {
		if _, err := SnapshotHash([]byte(raw)); err == nil {
			t.Fatal("invalid canonical value admitted", raw)
		}
	}
}
