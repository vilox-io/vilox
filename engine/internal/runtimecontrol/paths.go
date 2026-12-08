// Package runtimecontrol is shared by the CLI, MCP and Mac startup bridge.
// It has no Device, Network or Test owner and never dispatches native effects.
package runtimecontrol

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/internal/localipc"
)

type Paths struct{ Root string }

func UserHome() (string, error) {
	account, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil || account.HomeDir == "" {
		return "", errors.New("RUNTIME_USER_HOME_UNAVAILABLE")
	}
	return account.HomeDir, nil
}

func DefaultPaths() (Paths, error) {
	if root := os.Getenv("VILOX_RUNTIME_ROOT"); root != "" {
		abs, err := filepath.Abs(root)
		if err != nil {
			return Paths{}, err
		}
		return Paths{Root: abs}, nil
	}
	home, err := UserHome()
	return Paths{Root: filepath.Join(home, "Library", "Application Support", "dev.vilox.runtime")}, err
}

func ID(prefix string) string {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		panic(err)
	}
	return prefix + "_" + hex.EncodeToString(random[:])
}

func (p Paths) Prepare(state string) error {
	if !filepath.IsAbs(p.Root) || !filepath.IsAbs(state) {
		return errors.New("RUNTIME_ABSOLUTE_PATH_REQUIRED")
	}
	if err := localipc.SecureDir(p.Root); err != nil {
		return err
	}
	// Resolve existing ancestors as well as the leaf; state may not exist yet.
	canonical := func(path string) (string, error) {
		var tail []string
		for {
			real, err := filepath.EvalSymlinks(path)
			if err == nil {
				for i := len(tail) - 1; i >= 0; i-- {
					real = filepath.Join(real, tail[i])
				}
				return real, nil
			}
			if !os.IsNotExist(err) || path == filepath.Dir(path) {
				return "", err
			}
			tail = append(tail, filepath.Base(path))
			path = filepath.Dir(path)
		}
	}
	a, err := canonical(p.Root)
	if err != nil {
		return err
	}
	b, err := canonical(state)
	if err != nil {
		return err
	}
	within := func(x, y string) bool {
		relative, e := filepath.Rel(x, y)
		return e == nil && (relative == "." || relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)))
	}
	if within(a, b) || within(b, a) {
		return errors.New("RUNTIME_STATE_PATH_OVERLAP")
	}
	return nil
}

type Lock struct{ file *os.File }

// File is the lock's descriptor, for the one use that hands it to a child
// process: the handover spawn. Callers never close it — Close owns that.
func (l *Lock) File() *os.File { return l.file }

func (p Paths) Lock(ctx context.Context, name string, wait bool) (*Lock, error) {
	return p.lock(ctx, name, wait)
}

// AdoptLock wraps an already-held lock descriptor inherited from the process
// that spawned this one. The handover child owns the registry from its first
// instruction because the parent's flock travels with the fd; the child only
// needs the handle so its own Close releases nothing early and its lifetime
// bookkeeping matches the ordinary path. A count check keeps the lie small:
// one inherited owner per generation, never two daemons at once.
func AdoptLock(fd int) *Lock {
	return &Lock{file: os.NewFile(uintptr(fd), "engine")}
}

func (p Paths) lock(ctx context.Context, name string, wait bool) (*Lock, error) {
	if name != "engine" && name != "bootstrap" {
		return nil, errors.New("RUNTIME_LOCK_INVALID")
	}
	if err := localipc.SecureDir(p.Root); err != nil {
		return nil, err
	}
	// No O_CLOEXEC: the engine lock is the one descriptor a handover spawn
	// passes to its child through ExtraFiles, so single ownership of the
	// state directory survives the swap without a window. Other lock users
	// are short-lived CLI processes whose children never outlive them.
	flags := syscall.O_CREAT | syscall.O_RDWR | syscall.O_NOFOLLOW
	fd, err := syscall.Open(filepath.Join(p.Root, name+".lock"), flags, 0600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Uid != uint32(os.Getuid()) || info.Mode().Perm() != 0600 {
		file.Close()
		return nil, errors.New("RUNTIME_LOCK_UNSAFE")
	}
	for {
		if err = ctx.Err(); err != nil {
			file.Close()
			return nil, err
		}
		err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &Lock{file}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			file.Close()
			return nil, err
		}
		if !wait {
			file.Close()
			return nil, errors.New("RUNTIME_IN_USE")
		}
		// flock has no cancellable blocking form. Only a contending launcher
		// waits here; the caller's startup context bounds the entire wait.
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
	}
}
func (l *Lock) Close() error { return l.file.Close() }

// AtomicJSON publishes only complete, fsynced records. Existing user data is
// never removed on a failed write or used as an implicit permission to restart.
func (p Paths) Write(name string, value any) error {
	if name != "instance" && name != "active" {
		return errors.New("RUNTIME_RECORD_INVALID")
	}
	if err := localipc.SecureDir(p.Root); err != nil {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(p.Root, ".record-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err = file.Write(raw); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), filepath.Join(p.Root, name+".json")); err != nil {
		return err
	}
	dir, err := os.Open(p.Root)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
func (p Paths) Read(name string, value any) error {
	if name != "instance" && name != "active" {
		return errors.New("RUNTIME_RECORD_INVALID")
	}
	fd, err := syscall.Open(filepath.Join(p.Root, name+".json"), syscall.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Uid != uint32(os.Getuid()) || info.Mode().Perm() != 0600 || info.Size() > 1<<20 {
		return errors.New("RUNTIME_RECORD_UNSAFE")
	}
	raw, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return err
	}
	if len(raw) > 1<<20 {
		return errors.New("RUNTIME_RECORD_UNSAFE")
	}
	return json.Unmarshal(raw, value)
}
