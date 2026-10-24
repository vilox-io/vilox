// Package localipc owns the private Unix transport boundary. Operator authority
// comes from a separately bound socket and the kernel peer, never a header.
package localipc

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func SecureDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || stat.Uid != uint32(os.Getuid()) || info.Mode().Perm() != 0700 {
		return errors.New("RUNTIME_DIRECTORY_UNSAFE")
	}
	return nil
}

func Listen(path string) (net.Listener, error) {
	if len(path) > 103 {
		return nil, errors.New("RUNTIME_SOCKET_PATH_TOO_LONG")
	}
	if err := SecureDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(path); err == nil {
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || info.Mode()&os.ModeSocket == 0 || stat.Uid != uint32(os.Getuid()) {
			return nil, errors.New("RUNTIME_SOCKET_UNSAFE")
		}
		connection, dialErr := net.DialTimeout("unix", path, 300*time.Millisecond)
		if dialErr == nil {
			connection.Close()
			return nil, errors.New("RUNTIME_SOCKET_IN_USE")
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) && !os.IsNotExist(dialErr) {
			return nil, errors.New("RUNTIME_SOCKET_UNCONFIRMED")
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}

func SameUser(connection net.Conn) bool {
	unixConnection, ok := connection.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := unixConnection.SyscallConn()
	if err != nil {
		return false
	}
	var uid uint32
	var peerErr error
	err = raw.Control(func(fd uintptr) { uid, peerErr = peerUID(int(fd)) })
	return err == nil && peerErr == nil && uid == uint32(os.Getuid())
}

// PeerPID binds a startup receipt to the process on the local Unix connection.
func PeerPID(connection net.Conn) (int, error) {
	if !SameUser(connection) {
		return 0, errors.New("RUNTIME_PEER_INVALID")
	}
	raw, err := connection.(*net.UnixConn).SyscallConn()
	if err != nil {
		return 0, err
	}
	var pid int
	var peerErr error
	err = raw.Control(func(fd uintptr) { pid, peerErr = peerPID(int(fd)) })
	if err != nil {
		return 0, err
	}
	if peerErr != nil || pid <= 0 {
		return 0, fmt.Errorf("RUNTIME_PEER_INVALID: pid=%d error=%v", pid, peerErr)
	}
	return pid, nil
}
