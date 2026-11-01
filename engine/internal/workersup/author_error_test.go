package workersup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func TestActualCollectionErrorsRetainTypedAuthorDiagnostics(t *testing.T) {
	_, node, bootstrap := actualWorkerRuntime(t)
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	s := &Supervisor{Store: db, Node: node, Bootstrap: bootstrap}
	t.Cleanup(func() {
		if err := s.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	for _, source := range []string{`import {test} from '@vilox/test';test(`, `throw new Error('authored top level failure')`} {
		if err = os.WriteFile(filepath.Join(root, "case.vilox.ts"), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		_, err = s.Collect(context.Background(), "w", root, []string{"case.vilox.ts"}, map[string]any{})
		var author *AuthorError
		if !errors.As(err, &author) || author == nil || author.Phase != "collect" || author.Code != "AUTHOR_COLLECTION_ERROR" || author.Message == "" || author.Stack == "" {
			t.Fatalf("lost author cause: %#v %v", author, err)
		}
		if strings.Contains(err.Error(), "authored top") {
			t.Fatal("public error string exposed diagnostic", err)
		}
	}
	// A runtime/output failure remains infrastructure, even with an author file.
	failure := collectionWorker(t, `writeWorkerResult(JSON.stringify({error:'WORKER_FAILED'}));process.exitCode=65;`)
	_, err = failure.execute(context.Background(), []string{"collect"}, nil, time.Second)
	var author *AuthorError
	if err == nil || errors.As(err, &author) {
		t.Fatal("infrastructure became author error", err)
	}
}

func TestActualAttemptFailurePreservesCauseAndDoesNotPoisonLane(t *testing.T) {
	s, definition, _ := persistentFixture(t, func(string) string {
		return `import {test,OpError} from '@vilox/test';
 test('bad',{requires:{}},async()=>{const cause=Object.assign(new Error('model cause'),{code:'MODEL_TRANSPORT_FAILED'});const error=new OpError('MODEL_UNAVAILABLE',{});error.message='model original message';error.cause=cause;throw error});
 test('good',{requires:{}},async()=>{});`
	})
	err := runPersistentAttempt(t, s, definition, "bad", "bad-diagnostics", "device", context.Background())
	var author *AuthorError
	if !errors.As(err, &author) || author.Phase != "attempt" || author.Code != "MODEL_UNAVAILABLE" || author.Message != "model original message" || author.CauseCode != "MODEL_TRANSPORT_FAILED" || len(author.Failures) != 1 {
		t.Fatalf("lost operation cause: %#v %v", author, err)
	}
	_, pid, _ := contextReceipt(t, s, "bad-diagnostics")
	if err = runPersistentAttempt(t, s, definition, "good", "after-author-failure", "device", context.Background()); err != nil {
		t.Fatal(err)
	}
	_, next, _ := contextReceipt(t, s, "after-author-failure")
	if pid != next {
		t.Fatal("ordinary author failure retired reusable lane")
	}
}

func TestAuthorFailureValidationPreservesDiagnosticsAndRejectsInvalidEnvelope(t *testing.T) {
	failure := contracts.AuthorFailure{Stage: "body", Code: "AUTHOR_EXECUTION_ERROR", Message: "authored", Stack: "trace", DiagnosticsTruncated: true}
	result := map[string]any{"testId": "test", "hash": "frozen", "status": "error", "fenced": false, "error": failure.Code, "failures": []contracts.AuthorFailure{failure}}
	err := validateAttemptOutcome(result, ManifestTest{TestID: "test", Hash: "frozen"})
	var author *AuthorError
	if !errors.As(err, &author) || !author.DiagnosticsTruncated || author.Message != "authored" {
		t.Fatal(err)
	}
	failure.Message = strings.Repeat("x", 4001)
	result["failures"] = []contracts.AuthorFailure{failure}
	if err = validateAttemptOutcome(result, ManifestTest{TestID: "test", Hash: "frozen"}); err == nil || errors.As(err, &author) {
		t.Fatal("invalid authored envelope accepted", err)
	}
}

func TestActualRegistrationErrorIsTypedAndNextAttemptGetsFreshModuleState(t *testing.T) {
	s, definition, _ := persistentFixture(t, func(string) string {
		return `import {test} from '@vilox/test';
 if(process.env.VILOX_ATTEMPT_ID==='bad-registration')throw new TypeError('author registration cause');
 test('registered',{requires:{}},async()=>{});`
	})
	err := runPersistentAttempt(t, s, definition, "registered", "bad-registration", "device", context.Background())
	var author *AuthorError
	if !errors.As(err, &author) || author.Phase != "registration" || author.Code != "AUTHOR_REGISTRATION_ERROR" || author.Message != "author registration cause" || !strings.Contains(author.Stack, "TypeError") {
		t.Fatalf("lost registration cause: %#v %v", author, err)
	}
	_, pid, _ := contextReceipt(t, s, "bad-registration")
	if err = runPersistentAttempt(t, s, definition, "registered", "good-registration", "device", context.Background()); err != nil {
		t.Fatal(err)
	}
	_, next, _ := contextReceipt(t, s, "good-registration")
	if pid != next {
		t.Fatal("author registration error prevented fresh-isolate reuse")
	}
}
