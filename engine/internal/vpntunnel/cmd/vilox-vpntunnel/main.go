package main

/*
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"strings"
	"sync"
	"time"
	"unsafe"

	"dev.vilox/engine/internal/vpntunnel"
	"golang.org/x/sys/unix"
)

type entry struct {
	tunnel *vpntunnel.Tunnel
	token  C.uintptr_t
}

var registry = struct {
	sync.Mutex
	entries map[int64]entry
	next    int64
}{entries: map[int64]entry{}}

func nativeError(err error, out **C.char) {
	if err != nil {
		*out = C.CString(err.Error())
	}
}

//export ViloxTunnelStart
func ViloxTunnelStart(fd C.int, raw *C.char, token C.uintptr_t, errorOut **C.char, closedOut *C.int) C.longlong {
	var config struct {
		ProxyAddress string `json:"proxyAddress"`
	}
	decoder := json.NewDecoder(strings.NewReader(C.GoString(raw)))
	decoder.DisallowUnknownFields()
	decodeErr := decoder.Decode(&config)
	if decodeErr == nil {
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			decodeErr = errors.New("VPN_CONFIG_SINGLE_JSON_REQUIRED")
		}
	}
	if err := decodeErr; err != nil {
		closed := unix.Close(int(fd))
		if closed == nil {
			*closedOut = 1
		}
		nativeError(errors.Join(err, closed), errorOut)
		return 0
	}
	for _, address := range []string{config.ProxyAddress} {
		if endpoint, err := netip.ParseAddrPort(address); err != nil || endpoint.Port() == 0 {
			closed := unix.Close(int(fd))
			if closed == nil {
				*closedOut = 1
			}
			nativeError(errors.Join(errors.New("VPN_LITERAL_ENDPOINT_REQUIRED"), closed), errorOut)
			return 0
		}
	}
	dial := vpntunnel.ProtectedDialer(func(socket int) error {
		if C.vilox_protect(token, C.int(socket)) != 1 {
			return errors.New("VPN_SOCKET_PROTECT_REJECTED")
		}
		return nil
	})
	tunnel, closed, err := vpntunnel.AdoptFD(context.Background(), int(fd), vpntunnel.Config{
		OpenTCP: vpntunnel.ProxyConnector(config.ProxyAddress, dial), DialContext: dial,
		DNSExchange: func(query []byte) ([]byte, error) {
			original := C.CBytes(query)
			defer C.free(original)
			var answer unsafe.Pointer
			var size C.size_t
			var failure *C.char
			ok := C.vilox_resolve_dns(token, original, C.size_t(len(query)), &answer, &size, &failure)
			defer C.free(answer)
			defer C.free(unsafe.Pointer(failure))
			if ok != 1 {
				if failure != nil {
					return nil, errors.New(C.GoString(failure))
				}
				return nil, errors.New("VPN_DNS_CALLBACK_FAILED")
			}
			if size == 0 || size > 65535 {
				return nil, errors.New("VPN_DNS_ANSWER_LENGTH_INVALID")
			}
			return C.GoBytes(answer, C.int(size)), nil
		},
		CancelDNS: func() error {
			failure := C.vilox_cancel_dns(token)
			if failure == nil {
				return nil
			}
			defer C.free(unsafe.Pointer(failure))
			return errors.New(C.GoString(failure))
		},
		VirtualDNSAddresses: vpntunnel.AdvertisedDNSAddresses(),
		OnEvent: func(event vpntunnel.Event) error {
			raw, err := json.Marshal(struct {
				vpntunnel.Event
				At string `json:"at"`
			}{Event: event, At: time.Now().UTC().Format(time.RFC3339Nano)})
			if err != nil {
				return err
			}
			encoded := C.CString(string(raw))
			defer C.free(unsafe.Pointer(encoded))
			if C.vilox_event(token, encoded) != 1 {
				return errors.New("VPN_EVENT_PUBLICATION_REJECTED")
			}
			return nil
		},
	})
	if err != nil {
		if closed {
			*closedOut = 1
		}
		nativeError(err, errorOut)
		return 0
	}
	registry.Lock()
	defer registry.Unlock()
	registry.next++
	registry.entries[registry.next] = entry{tunnel: tunnel, token: token}
	return C.longlong(registry.next)
}

func lookup(handle C.longlong) (entry, error) {
	registry.Lock()
	defer registry.Unlock()
	value, exists := registry.entries[int64(handle)]
	if !exists {
		return entry{}, errors.New("VPN_NATIVE_HANDLE_UNKNOWN")
	}
	return value, nil
}

//export ViloxTunnelStop
func ViloxTunnelStop(handle C.longlong) *C.char {
	value, err := lookup(handle)
	if err != nil {
		return C.CString(err.Error())
	}
	value.tunnel.Stop()
	return nil
}

//export ViloxTunnelWait
func ViloxTunnelWait(handle C.longlong, timeoutMs C.longlong) *C.char {
	result := struct {
		Retired         bool   `json:"retired"`
		Error           string `json:"error,omitempty"`
		RetirementError string `json:"retirementError,omitempty"`
	}{}
	value, err := lookup(handle)
	if err == nil {
		ctx := context.Background()
		cancel := func() {}
		if timeoutMs < -1 {
			err = errors.New("VPN_WAIT_BUDGET_INVALID")
		}
		if timeoutMs >= 0 {
			if uint64(timeoutMs) > uint64((1<<63-1)/int64(time.Millisecond)) {
				err = errors.New("VPN_WAIT_DURATION_UNREPRESENTABLE")
			} else {
				ctx, cancel = context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
			}
		}
		if err == nil {
			err = value.tunnel.Wait(ctx)
			result.Retired = value.tunnel.Retired()
			if closeErr := value.tunnel.CloseError(); closeErr != nil {
				result.RetirementError = closeErr.Error()
			}
		}
		cancel()
	}
	if err != nil {
		result.Error = err.Error()
	}
	raw, _ := json.Marshal(result)
	return C.CString(string(raw))
}

//export ViloxTunnelRelease
func ViloxTunnelRelease(handle C.longlong, tokenOut *C.uintptr_t) *C.char {
	registry.Lock()
	defer registry.Unlock()
	value, exists := registry.entries[int64(handle)]
	if !exists {
		return C.CString("VPN_NATIVE_HANDLE_UNKNOWN")
	}
	if !value.tunnel.Retired() {
		return C.CString("VPN_NATIVE_PRODUCERS_NOT_RETIRED")
	}
	delete(registry.entries, int64(handle))
	*tokenOut = value.token
	return nil
}

func main() {}
