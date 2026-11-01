package workersup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestMockCollectionFailuresExposeOnlyControlledCodes(t *testing.T) {
	for _, code := range []string{"UNSCOPED_MOCK_RULES_UNSUPPORTED", "INVALID_MOCK_SCOPES", "INVALID_MOCK_CONFIG", "INVALID_MOCKSET", "UNSAFE_JSON_INTEGER"} {
		t.Run(code, func(t *testing.T) {
			s := collectionWorker(t, fmt.Sprintf(`writeWorkerResult(JSON.stringify({error:%q,message:'private mock body',details:{password:'secret'}}));process.exitCode=65;`, code))
			_, err := s.execute(context.Background(), []string{"collect"}, nil, time.Second)
			var failure *CollectionError
			if !errors.As(err, &failure) || failure.Error() != code || failure.PublicMessage() == "Collection failed." || strings.Contains(failure.PublicMessage(), "private") || strings.Contains(failure.PublicMessage(), "secret") {
				t.Fatal("controlled collection failure lost its safe explanation", err)
			}
			_, err = s.execute(context.Background(), []string{"attempt"}, nil, time.Second)
			if err == nil || errors.As(err, &failure) {
				t.Fatal("Mock collection code changed attempt failure semantics", err)
			}
		})
	}
}
