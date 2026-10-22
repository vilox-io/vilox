package providers

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"testing"
)

func TestPreparationBindingNumbersSurviveDurableRoundTrip(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	record := contracts.PreparationRecord{PreparationID: "prepare", WorkspaceID: "workspace", BindingProof: map[string]any{"forwardPort": 38191}}
	if err = db.Put(context.Background(), "preparation", record.PreparationID, record.WorkspaceID, record); err != nil {
		t.Fatal(err)
	}
	var loaded contracts.PreparationRecord
	if _, err = db.Get(context.Background(), "preparation", record.PreparationID, &loaded); err != nil {
		t.Fatal(err)
	}
	if BindingInt(record, "forwardPort") != 38191 || BindingInt(loaded, "forwardPort") != 38191 {
		t.Fatal("durable numeric representation lost the owned port", loaded.BindingProof)
	}
	for _, invalid := range []any{json.Number("38191.5"), json.Number("9223372036854775808"), "38191", nil} {
		loaded.BindingProof["forwardPort"] = invalid
		if BindingInt(loaded, "forwardPort") != 0 {
			t.Fatal("invalid port proof was coerced", invalid)
		}
	}
}
