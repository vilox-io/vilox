package workersup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func collectionWorker(t *testing.T, body string) *Supervisor {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node runtime unavailable")
	}
	bootstrap := filepath.Join(t.TempDir(), "worker.mjs")
	if err = os.WriteFile(bootstrap, []byte(framedWorkerFixture(body)), 0600); err != nil {
		t.Fatal(err)
	}
	return &Supervisor{Node: node, Bootstrap: bootstrap}
}

func TestCollectionOnlyExposesFixedAllowedErrorCodes(t *testing.T) {
	s := collectionWorker(t, `writeWorkerResult(JSON.stringify({error:'DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS',message:'private author content'}));process.exitCode=65;`)
	_, err := s.execute(context.Background(), []string{"collect"}, nil, time.Second)
	var failure *CollectionError
	if !errors.As(err, &failure) || failure.Error() != "DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS" || !strings.Contains(failure.PublicMessage(), "vilox.config.ts") || strings.Contains(failure.PublicMessage(), "private") {
		t.Fatal(err)
	}
	s = collectionWorker(t, `writeWorkerResult(JSON.stringify({error:'arbitrary secret exception',message:'private author content'}));console.error('private stderr');process.exitCode=65;`)
	_, err = s.execute(context.Background(), []string{"collect"}, nil, time.Second)
	if err == nil || errors.As(err, &failure) || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "secret") {
		t.Fatal("arbitrary worker data became a public collection error", err)
	}
}

func TestCollectionErrorCannotOverrideTimeoutCancellationOrAttemptOutcome(t *testing.T) {
	s := collectionWorker(t, `writeWorkerResult(JSON.stringify({error:'INVALID_EXPLICIT_ASSET_CLOSURE'}));setInterval(()=>{},1000);`)
	_, err := s.execute(context.Background(), []string{"collect"}, nil, 100*time.Millisecond)
	if !errors.Is(err, ErrWorkerTimedOut) {
		t.Fatal("collection code replaced the execution budget outcome", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = s.execute(ctx, []string{"collect"}, nil, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatal("collection code replaced cancellation", err)
	}
	s = collectionWorker(t, `writeWorkerResult(JSON.stringify({error:'INVALID_EXPLICIT_ASSET_CLOSURE'}));process.exitCode=65;`)
	_, err = s.execute(context.Background(), []string{"attempt"}, nil, time.Second)
	var failure *CollectionError
	if err == nil || errors.As(err, &failure) {
		t.Fatal("collect error changed attempt process-failure semantics", err)
	}
}
