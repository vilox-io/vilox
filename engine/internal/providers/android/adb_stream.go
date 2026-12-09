package android

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func nativeServiceURL(endpoint string) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, errors.New("ANDROID_NATIVE_SERVICE_ENDPOINT_INVALID")
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 || endpoint != "http://127.0.0.1:"+strconv.FormatUint(port, 10) {
		return nil, errors.New("ANDROID_NATIVE_SERVICE_ENDPOINT_INVALID")
	}
	return u, nil
}

func (p *Provider) openNativeAgent(ctx context.Context, d contracts.Device, endpoint string) (*providers.Agent, error) {
	u, err := nativeServiceURL(endpoint)
	if err != nil {
		return nil, err
	}
	// The carrier is replaceable. Hardware identity is checked on attachment;
	// the subsequent hello verifies the actual execution session.
	transport, err := p.pinTransport(ctx, d)
	if err != nil {
		return nil, err
	}
	return openNativeAgentOnTransport(endpoint, u, transport)
}

// Attachment must open the carrier it just verified, rather than resolving an
// address again and potentially selecting a different USB or network alias.
func (p *Provider) nativeProviderOnTransport(transport *lifecycleTransport) *providers.PlatformProvider {
	scoped := *p.PlatformProvider
	scoped.DialAgent = func(ctx context.Context, _ contracts.Device, endpoint string) (*providers.Agent, error) {
		u, err := nativeServiceURL(endpoint)
		if err != nil {
			return nil, err
		}
		return openNativeAgentOnTransport(endpoint, u, transport)
	}
	return &scoped
}

// The source observer has already qualified this exact carrier and boot.
// The dialer outlives the preparation that pinned the transport: keep-alive
// replacement and authority reconnects dial again long after a USB reconnect
// may have replaced the server-side transport handle, so every connection
// resolves the target's current id against the live inventory first.
func openNativeAgentOnTransport(endpoint string, u *url.URL, transport *lifecycleTransport) (*providers.Agent, error) {
	network, server, err := adbServerAddress()
	if err != nil {
		return nil, err
	}
	return providers.NewAgentWithDialer(endpoint, func(ctx context.Context, _, _ string) (net.Conn, error) {
		id, err := transport.currentID(ctx)
		if err != nil {
			return nil, err
		}
		return openADBStream(ctx, network, server, id, "tcp:"+u.Port())
	})
}

// adbServerAddress follows the ADB client's configured server, not the phone's
// Wi-Fi address. Device selection is performed on that server's current handle.
func adbServerAddress() (network, address string, err error) {
	if raw := os.Getenv("ADB_SERVER_SOCKET"); raw != "" {
		switch {
		case strings.HasPrefix(raw, "localfilesystem:"):
			path := strings.TrimPrefix(raw, "localfilesystem:")
			if !strings.HasPrefix(path, "/") || strings.ContainsRune(path, 0) {
				return "", "", errors.New("ANDROID_ADB_SERVER_ADDRESS_INVALID")
			}
			return "unix", path, nil
		case strings.HasPrefix(raw, "tcp:"):
			address := strings.TrimPrefix(raw, "tcp:")
			if _, _, err := net.SplitHostPort(address); err != nil {
				return "", "", errors.New("ANDROID_ADB_SERVER_ADDRESS_INVALID")
			}
			return "tcp", address, nil
		default:
			return "", "", errors.New("ANDROID_ADB_SERVER_SOCKET_UNSUPPORTED")
		}
	}
	host, port := os.Getenv("ANDROID_ADB_SERVER_ADDRESS"), os.Getenv("ANDROID_ADB_SERVER_PORT")
	if host == "" {
		host = "127.0.0.1"
	}
	if port == "" {
		port = "5037"
	}
	n, e := strconv.ParseUint(port, 10, 16)
	if e != nil || n == 0 {
		return "", "", errors.New("ANDROID_ADB_SERVER_ADDRESS_INVALID")
	}
	return "tcp", net.JoinHostPort(host, port), nil
}

// openADBStream speaks the public smart-socket service protocol. No local
// forward is allocated and no mutating shell command is retried. The caller
// has already resolved and verified this transport for the stable device.
func openADBStream(ctx context.Context, network, server, transport, service string) (net.Conn, error) {
	id, err := strconv.ParseUint(transport, 10, 64)
	if err != nil || id == 0 || strconv.FormatUint(id, 10) != transport || service == "" {
		return nil, errors.New("ANDROID_ADB_STREAM_TARGET_INVALID")
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, server)
	if err != nil {
		return nil, fmt.Errorf("ANDROID_ADB_SERVER_UNREACHABLE: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline := time.Now().Add(5 * time.Second)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	if err = conn.SetDeadline(deadline); err == nil {
		err = adbService(conn, "host:transport-id:"+transport)
	}
	if err == nil {
		err = adbService(conn, service)
	}
	if err == nil {
		err = conn.SetDeadline(time.Time{})
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return conn, nil
}

func adbService(conn net.Conn, service string) error {
	if len(service) > 0xffff {
		return errors.New("ANDROID_ADB_SERVICE_TOO_LARGE")
	}
	frame := []byte(fmt.Sprintf("%04x%s", len(service), service))
	for len(frame) != 0 {
		n, err := conn.Write(frame)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		frame = frame[n:]
	}
	var reply [4]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	switch string(reply[:]) {
	case "OKAY":
		return nil
	case "FAIL":
		if _, err := io.ReadFull(conn, reply[:]); err != nil {
			return err
		}
		n, err := strconv.ParseUint(string(reply[:]), 16, 16)
		if err != nil {
			return errors.New("ANDROID_ADB_SERVICE_REPLY_INVALID")
		}
		message := make([]byte, int(n))
		if _, err = io.ReadFull(conn, message); err != nil {
			return err
		}
		return fmt.Errorf("ANDROID_ADB_SERVICE_REFUSED: %s", strings.TrimSpace(string(message)))
	default:
		return errors.New("ANDROID_ADB_SERVICE_REPLY_INVALID")
	}
}
