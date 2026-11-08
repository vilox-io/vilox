//go:build darwin || linux || android

package vpntunnel

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// AdoptFD takes ownership on entry, including failure. Native callers must
// detach exactly once and must never close or reuse that integer afterwards.
// The boolean reports confirmed FD closure when construction fails.
func AdoptFD(ctx context.Context, fd int, config Config) (*Tunnel, bool, error) {
	if fd < 0 {
		return nil, false, errors.New("TUN_FD_INVALID")
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		closed := unix.Close(fd)
		return nil, closed == nil, errors.Join(err, closed)
	}
	packets := os.NewFile(uintptr(fd), "vilox-tun")
	tunnel, err := New(ctx, packets, config)
	if err != nil {
		var failure *ConstructionError
		closed := errors.As(err, &failure) && failure.PacketClosed && failure.ProducersRetired
		return nil, closed, err
	}
	return tunnel, false, nil
}

// ProtectedDialer rejects hostname inputs before the Go resolver can create an
// unprotected DNS socket. Control runs before connect for every TCP/UDP socket.
func ProtectedDialer(protect func(int) error) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" && network != "udp" {
			return nil, errors.New("PROTECTED_SOCKET_NETWORK_INVALID")
		}
		if _, err := netip.ParseAddrPort(address); err != nil {
			return nil, errors.New("PROTECTED_SOCKET_LITERAL_ADDRESS_REQUIRED")
		}
		dialer := net.Dialer{Control: func(_, _ string, raw syscall.RawConn) error {
			var rejected error
			if err := raw.Control(func(fd uintptr) { rejected = protect(int(fd)) }); err != nil {
				return err
			}
			return rejected
		}}
		return dialer.DialContext(ctx, network, address)
	}
}
