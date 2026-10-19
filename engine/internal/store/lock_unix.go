//go:build darwin || linux

package store

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

type Lock struct{ f *os.File }

func Singleton(root string) (*Lock, error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	f, e := os.OpenFile(filepath.Join(root, "host.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, fmt.Errorf("another host owns this state root: %w", e)
	}
	return &Lock{f}, nil
}
func (l *Lock) Close() error {
	e := syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	e2 := l.f.Close()
	if e != nil {
		return e
	}
	return e2
}
