//go:build darwin && cgo

package android

/*
#include "wireless_discovery_darwin.h"
*/
import "C"

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

func (p *Provider) discoverWirelessServices(ctx context.Context) ([]contracts.WirelessCandidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Bonjour browses are continuous. Take one finite snapshot within the same
	// ten-second budget as ADB discovery; MoreComing is not enumeration completion.
	deadline := time.Now().Add(10 * time.Second)
	state := C.vilox_bonjour_open()
	if state == nil {
		return nil, errors.New("ANDROID_BONJOUR_ALLOCATION_FAILED")
	}
	defer C.vilox_bonjour_close(state)
	if code := C.vilox_bonjour_error(state); code != 0 {
		return nil, fmt.Errorf("ANDROID_BONJOUR_ERROR:%d", int(code))
	}
	fd := int(C.vilox_bonjour_fd(state))
	if fd < 0 {
		return nil, errors.New("ANDROID_BONJOUR_SOCKET_UNAVAILABLE")
	}
	wakeRead, wakeWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer wakeRead.Close()
	defer wakeWrite.Close()
	joined := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(joined)
		_, _ = wakeWrite.Write([]byte{1})
	})
	defer func() {
		if !stop() {
			<-joined
		}
	}()
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}, {Fd: int32(wakeRead.Fd()), Events: unix.POLLIN}}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		n, err := unix.Poll(fds, int((remaining+time.Millisecond-1)/time.Millisecond))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if n == 0 {
			break
		}
		if fds[1].Revents != 0 {
			return nil, ctx.Err()
		}
		if fds[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
			return nil, errors.New("ANDROID_BONJOUR_CONNECTION_CLOSED")
		}
		if fds[0].Revents&unix.POLLIN != 0 {
			if code := C.vilox_bonjour_process(state); code != 0 {
				return nil, fmt.Errorf("ANDROID_BONJOUR_ERROR:%d", int(code))
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	services := []contracts.WirelessCandidate{}
	seen := map[string]bool{}
	kinds := [...]string{"pairing_service", "connect_service", "legacy_service"}
	for i := 0; i < 1024; i++ {
		var candidate C.vilox_bonjour_candidate
		if C.vilox_bonjour_candidate_at(state, C.int(i), &candidate) == 0 {
			continue
		}
		address, err := netip.ParseAddr(C.GoString(&candidate.address[0]))
		if err != nil {
			return nil, errors.New("ANDROID_BONJOUR_ADDRESS_INVALID")
		}
		if address.IsLinkLocalUnicast() && address.Is6() {
			scope := candidate.scope_id
			if scope == 0 {
				scope = candidate.interface_index
			}
			if scope == 0 {
				return nil, errors.New("ANDROID_BONJOUR_INTERFACE_REQUIRED")
			}
			address = address.WithZone(strconv.FormatUint(uint64(scope), 10))
		}
		target := net.JoinHostPort(address.String(), strconv.Itoa(int(candidate.port)))
		name := C.GoString(&candidate.name[0])
		if !providers.WirelessNetworkAddress(target) || strings.ContainsAny(name, "\x00\r\n") {
			return nil, errors.New("ANDROID_WIRELESS_DISCOVERY_INVALID")
		}
		kind := kinds[int(candidate.kind)]
		key := kind + "\x00" + name + "\x00" + target
		if !seen[key] {
			seen[key] = true
			services = append(services, contracts.WirelessCandidate{Name: name, Kind: kind, Target: target, Transport: "network"})
		}
	}
	sortWirelessCandidates(services)
	return services, nil
}
