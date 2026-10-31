package api

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// A scope denial carries detail ("FORBIDDEN: policy.admin"); the public code
// must stay FORBIDDEN instead of collapsing to OPERATION_FAILED.
func TestRPCScopeDenialReturnsForbiddenCode(t *testing.T) {
	s, _ := testAPI(t)
	viewer, err := s.Auth.Client(context.Background(), "viewer", "desktop", []string{"view"})
	if err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("%d:%s", time.Now().UnixMilli(), "scope-denial-regression")
	status, response := request(t, s, viewer, "workspace.create", "", id, map[string]any{"name": "x", "root": t.TempDir(), "apps": map[string]string{"android": "example.app"}})
	if status != 403 || response.Error.Code != "FORBIDDEN" {
		t.Fatalf("status=%d code=%q", status, response.Error.Code)
	}
}
