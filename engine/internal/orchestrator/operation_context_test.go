package orchestrator

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAttemptOperationsInheritTheActualCaseDeadlineWithoutResettingIt(t *testing.T) {
	o := &Orchestrator{}
	deadline := time.Now().Add(3 * time.Minute)
	author, cancelAuthor := context.WithDeadline(context.Background(), deadline)
	defer cancelAuthor()
	o.boundAttemptExecution("attempt", author)
	for range 2 {
		operation, cancel := o.attemptOperationContext(context.Background(), "attempt")
		actual, ok := operation.Deadline()
		cancel()
		if !ok || !actual.Equal(deadline) {
			t.Fatal("operation lost or restarted the author's absolute deadline", actual, deadline)
		}
	}
	shortDeadline := time.Now().Add(time.Second)
	short, cancelShort := context.WithDeadline(context.Background(), shortDeadline)
	defer cancelShort()
	operation, cancel := o.attemptOperationContext(short, "attempt")
	defer cancel()
	actual, _ := operation.Deadline()
	if !actual.Equal(shortDeadline) {
		t.Fatal("case deadline extended an explicit shorter operation", actual)
	}
	cancelShort()
	if !errors.Is(operation.Err(), context.Canceled) {
		t.Fatal("operation lost caller cancellation", operation.Err())
	}
}

func TestExpiredAttemptDeadlineRejectsNewOperationsImmediately(t *testing.T) {
	o := &Orchestrator{}
	author, cancelAuthor := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelAuthor()
	o.boundAttemptExecution("expired", author)
	operation, cancel := o.attemptOperationContext(context.Background(), "expired")
	defer cancel()
	if !errors.Is(operation.Err(), context.DeadlineExceeded) {
		t.Fatal("expired author received a fresh operation budget", operation.Err())
	}
}
