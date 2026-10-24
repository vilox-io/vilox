package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"testing"
)

func TestSnapshotRetentionUsesExactIntegerAndRejectsInvalidDeclaration(t *testing.T) {
	n := setupNet(t)
	ctx := context.Background()
	for _, value := range []any{json.Number("1"), json.Number("3650")} {
		if err := n.DB.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Evidence: map[string]any{"retentionDays": value}}); err != nil {
			t.Fatal(err)
		}
		_, days, err := n.snapshotPolicy(ctx, "w")
		expected, _ := contracts.JSONInteger(value)
		if err != nil || days != int(expected) {
			t.Fatal(value, days, err)
		}
	}
	for _, value := range []any{json.Number("0"), json.Number("3651"), json.Number("1.5"), "7", true, nil} {
		if err := n.DB.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Policy: map[string]any{}, Evidence: map[string]any{"retentionDays": value}}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := n.snapshotPolicy(ctx, "w"); err == nil {
			t.Fatal("invalid declared retention silently became default", value)
		}
	}
}
