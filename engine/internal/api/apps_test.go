package api

import (
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/store"
)

func testServer(t *testing.T) *Server {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &Server{Store: db}
}

func TestTerminalAppOperationReportsPlatformFailure(t *testing.T) {
	s := testServer(t)
	response := s.response(nil, &appOperationError{
		operationID: "app_test",
		state:       "failed",
		code:        "PLATFORM_COMMAND_FAILED",
		detail:      "failed:PLATFORM_COMMAND_FAILED",
	})
	if response.Error.Code != "PLATFORM_COMMAND_FAILED" {
		t.Fatalf("error code = %q", response.Error.Code)
	}
	data, ok := response.Error.Data.(map[string]any)
	if !ok {
		t.Fatalf("error data = %#v", response.Error.Data)
	}
	if data["operationId"] != "app_test" || data["state"] != "failed" ||
		data["errorCode"] != "PLATFORM_COMMAND_FAILED" || data["errorDetail"] != "failed:PLATFORM_COMMAND_FAILED" {
		t.Fatalf("error data = %#v", data)
	}
}

func TestUnknownAppOperationKeepsUnconfirmedCode(t *testing.T) {
	s := testServer(t)
	response := s.response(nil, &appOperationError{operationID: "app_test", state: "unconfirmed"})
	if response.Error.Code != "APP_OPERATION_RESULT_UNCONFIRMED" {
		t.Fatalf("error code = %q", response.Error.Code)
	}
	data, ok := response.Error.Data.(map[string]any)
	if !ok || data["operationId"] != "app_test" || data["state"] != "unconfirmed" {
		t.Fatalf("error data = %#v", response.Error.Data)
	}
}
