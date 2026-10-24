package netplane

import (
	"bytes"
	"dev.vilox/engine/internal/store"
	"sync"
	"testing"
)

func TestConcurrentSessionsKeepOneCaptureCA(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const count = 8
	values := make(chan *CA, count)
	failures := make(chan error, count)
	var group sync.WaitGroup
	for i := 0; i < count; i++ {
		group.Go(func() {
			ca, err := EnsureCA(db, "workspace")
			if err != nil {
				failures <- err
			} else {
				values <- ca
			}
		})
	}
	group.Wait()
	close(values)
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	saved, err := ReadCA(db, "workspace")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for ca := range values {
		seen++
		if !bytes.Equal(ca.PEM, saved.PEM) {
			t.Fatal("concurrent creation replaced capture trust")
		}
	}
	if seen != count {
		t.Fatal("missing CA results", seen)
	}
	if _, err := ReadCA(db, "missing"); err == nil {
		t.Fatal("read created a CA")
	}
}
