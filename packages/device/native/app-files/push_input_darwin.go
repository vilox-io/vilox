package main

import (
	"io"
	"net"
	"strconv"
	"time"
)

func openPushInput(port int, timeout time.Duration) (io.ReadWriteCloser, error) {
	return net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), timeout)
}
