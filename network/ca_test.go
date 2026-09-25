package network

import (
	"bytes"
	"sync"
	"testing"
)

func TestConcurrentLoadCAUsesOneCertificate(t *testing.T) {
	dir := t.TempDir()
	const workers = 8
	certs := make([][]byte, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range certs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ca, err := LoadCA(dir)
			errs[i] = err
			if err == nil {
				certs[i] = ca.Certificate[0]
			}
		}(i)
	}
	wg.Wait()
	for i := range certs {
		if errs[i] != nil {
			t.Fatalf("worker %d: %v", i, errs[i])
		}
		if !bytes.Equal(certs[0], certs[i]) {
			t.Fatalf("worker %d loaded a different CA", i)
		}
	}
}
