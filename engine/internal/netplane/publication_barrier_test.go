package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"sync"
	"testing"
	"time"
)

// Occupy real bounded preparation workers. Stream producers must retain their
// admitted buffers and drain them even while publication cannot progress.
func pauseEvidencePreparation(t *testing.T, n *Netplane) func() {
	t.Helper()
	entered := make(chan struct{}, contracts.EvidencePrepareConcurrency)
	proceed := make(chan struct{})
	done := make(chan error, contracts.EvidencePrepareConcurrency)
	for i := 0; i < contracts.EvidencePrepareConcurrency; i++ {
		go func() {
			_, release, err := n.Evidence.PutStagePinned(context.Background(), "w", nil, func([]contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
				entered <- struct{}{}
				<-proceed
				return nil, nil, nil
			})
			if release != nil {
				release()
			}
			done <- err
		}()
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			close(proceed)
			for i := 0; i < contracts.EvidencePrepareConcurrency; i++ {
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(5 * time.Second):
					t.Error("publication barrier did not drain")
				}
			}
		})
	}
	t.Cleanup(release)
	for i := 0; i < contracts.EvidencePrepareConcurrency; i++ {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("publisher preparation did not start")
		}
	}
	return release
}
func awaitCaptureBatch(t *testing.T, s *streamCapture) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(s.input) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("stream publisher did not receive batch")
		}
		time.Sleep(time.Millisecond)
	}
}
