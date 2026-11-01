package api

import (
	"errors"
	"fmt"
	"testing"

	"dev.vilox/engine/internal/workersup"
)

func TestAuthorFailureRetainsItsTypedBoundaryAcrossRPC(t *testing.T) {
	s, _ := testAPI(t)
	author := &workersup.AuthorError{Phase: "collect", Code: "AUTHOR_COLLECTION_ERROR", Message: "source did not compile", Stack: "test.vilox.ts:4", CauseCode: "MODEL_UNAVAILABLE", DiagnosticsTruncated: true}
	response := s.response(nil, fmt.Errorf("collection: %w", author))
	data, ok := response.Error.Data.(map[string]any)
	if response.Error.Code != author.Code || !ok || data["authorError"] != author {
		t.Fatalf("typed author failure lost: %+v", response.Error)
	}
	infrastructure := s.response(nil, errors.New("WORKER_EXECUTION_FAILED"))
	if infrastructure.Error.Code != "WORKER_EXECUTION_FAILED" || infrastructure.Error.Data != nil {
		t.Fatalf("infrastructure failure mislabeled: %+v", infrastructure.Error)
	}
}
