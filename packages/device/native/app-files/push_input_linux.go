package main

import (
	"io"
	"os"
	"syscall"
	"time"
)

// Harmony's debug shell permits blocking connect but denies SO_ERROR used by
// Go's nonblocking dialer. This channel is IPv4 loopback only. main's native
// execution timer bounds connect and reads; the host owns the reverse forward.
func openPushInput(port int, _ time.Duration) (io.ReadWriteCloser, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, syscall.IPPROTO_TCP)
	if err != nil {
		return nil, err
	}
	if err = syscall.Connect(fd, &syscall.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), "owned-upload-loopback"), nil
}
