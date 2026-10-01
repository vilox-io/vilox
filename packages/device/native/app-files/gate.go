package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"syscall"
)

var gateTokenPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var errGateRevoked = errors.New("gate revoked")

type gateOperation int

const (
	gateRead gateOperation = iota
	gateDrain
	gateRevoke
	gateMutation
)

func fileIdentity(info os.FileInfo) string {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d", stat.Uid, stat.Dev, stat.Ino)
}

// Preparation creates this file explicitly. Reads never create or reactivate it.
// Both sides lock the same admitted inode, not merely a pathname or remote PID.
func lockGate(name, identity, token string, operation gateOperation) (*os.File, error) {
	if !gateTokenPattern.MatchString(token) {
		return nil, errors.New("invalid gate token")
	}
	flags, lock := os.O_RDONLY, syscall.LOCK_SH
	if operation != gateRead {
		lock = syscall.LOCK_EX
	}
	if operation == gateRevoke {
		flags = os.O_RDWR
	}
	fd, err := syscall.Open(name, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "app-file-gate")
	accepted := false
	defer func() {
		if !accepted {
			_ = file.Close()
		}
	}()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || fileIdentity(info) != identity {
		return nil, errors.New("gate identity mismatch")
	}
	stat := info.Sys().(*syscall.Stat_t)
	if stat.Uid != uint32(os.Getuid()) || stat.Nlink != 1 {
		return nil, errors.New("gate owner or link mismatch")
	}
	for {
		err = syscall.Flock(fd, lock)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	// A replacement while waiting must not admit a different preparation.
	current, err := os.Lstat(name)
	if err != nil || !current.Mode().IsRegular() || current.Mode().Perm() != 0600 || fileIdentity(current) != identity || current.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, errors.New("gate pathname changed")
	}
	data, err := io.ReadAll(io.LimitReader(file, 128))
	active, revoked := "vela-files-gate-v1 "+token+" active\n", "vela-files-gate-v1 "+token+" revoked\n"
	if err != nil || (string(data) != active && string(data) != revoked) {
		return nil, errors.New("gate state mismatch")
	}
	if operation != gateRevoke && string(data) == revoked {
		return nil, errGateRevoked
	}
	if operation == gateRevoke {
		// The exclusive lock proves every admitted reader released its lock.
		// Revocation is monotonic: delayed launches can only refuse this gate.
		if _, err = file.WriteAt([]byte(revoked), 0); err != nil {
			return nil, err
		}
		if err = file.Truncate(int64(len(revoked))); err != nil {
			return nil, err
		}
		if err = file.Sync(); err != nil {
			return nil, err
		}
	}
	accepted = true
	return file, nil
}
