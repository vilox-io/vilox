package harmony

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// harmonyDeviceEndpointLease owns one host forward independently from the
// prepared Agent and capture routes. Its host port remains reserved until the
// exact forward is observed absent or removed, so a repeated close cannot
// release a later endpoint that reuses the port.
type harmonyDeviceEndpointLease struct {
	mu       sync.Mutex
	hostPort int
	target   string
	local    string
	remote   string
	released bool
}

var harmonyDeviceEndpointOwners = struct {
	sync.Mutex
	byPort map[int]*harmonyDeviceEndpointLease
}{byPort: map[int]*harmonyDeviceEndpointLease{}}

func reserveHarmonyDeviceEndpoint(target string, port int) (*harmonyDeviceEndpointLease, error) {
	for {
		hostPort, err := providers.FreePort()
		if err != nil {
			return nil, err
		}
		lease := &harmonyDeviceEndpointLease{
			hostPort: hostPort,
			target:   target,
			local:    "tcp:" + strconv.Itoa(hostPort),
			remote:   "tcp:" + strconv.Itoa(port),
		}
		harmonyDeviceEndpointOwners.Lock()
		if harmonyDeviceEndpointOwners.byPort[hostPort] == nil {
			harmonyDeviceEndpointOwners.byPort[hostPort] = lease
			harmonyDeviceEndpointOwners.Unlock()
			return lease, nil
		}
		harmonyDeviceEndpointOwners.Unlock()
	}
}

func (l *harmonyDeviceEndpointLease) releasePort() {
	harmonyDeviceEndpointOwners.Lock()
	if harmonyDeviceEndpointOwners.byPort[l.hostPort] == l {
		delete(harmonyDeviceEndpointOwners.byPort, l.hostPort)
	}
	harmonyDeviceEndpointOwners.Unlock()
}

func (p *Provider) runHarmonyFPort(ctx context.Context, target string, args ...string) ([]byte, error) {
	return providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    append([]string{"-t", target, "fport"}, args...),
		Timeout: 10 * time.Second,
	})
}

func (p *Provider) closeHarmonyDeviceEndpoint(ctx context.Context, lease *harmonyDeviceEndpointLease) error {
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.released {
		return nil
	}
	rows, err := p.proxyInventory(ctx, lease.target)
	if err != nil {
		return err
	}
	present, err := streamForwardPresent(rows, lease.target, lease.local, lease.remote)
	if err != nil {
		return err
	}
	if present {
		raw, err := p.runHarmonyFPort(ctx, lease.target, "rm", lease.local, lease.remote)
		if err != nil {
			return err
		}
		if bytes.Contains(raw, []byte("[Fail]")) {
			return errors.New("HARMONY_FORWARD_REMOVE_FAILED")
		}
	}
	lease.released = true
	lease.releasePort()
	return nil
}

func (p *Provider) OpenDeviceEndpoint(ctx context.Context, d contracts.Device, port int) (string, func(context.Context) error, error) {
	if d.Platform != "harmony" || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n") {
		return "", nil, errors.New("HARMONY_EXPLICIT_DEBUG_TARGET_REQUIRED")
	}
	if port < 1 || port > 65535 {
		return "", nil, errors.New("HARMONY_DEVICE_ENDPOINT_PORT_INVALID")
	}
	lease, err := reserveHarmonyDeviceEndpoint(d.DebugTarget, port)
	if err != nil {
		return "", nil, err
	}
	rows, err := p.proxyInventory(ctx, lease.target)
	if err != nil {
		lease.releasePort()
		return "", nil, err
	}
	present, err := streamForwardPresent(rows, lease.target, lease.local, lease.remote)
	if err != nil {
		lease.releasePort()
		return "", nil, err
	}
	hostOccupied := false
	for _, row := range rows {
		if row.Direction == "forward" && row.First == lease.local {
			hostOccupied = true
			break
		}
	}
	if present || hostOccupied {
		lease.releasePort()
		return "", nil, errors.New("HARMONY_FORWARD_HOST_PORT_IN_USE")
	}
	raw, err := p.runHarmonyFPort(ctx, lease.target, lease.local, lease.remote)
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		cleanupErr := p.closeHarmonyDeviceEndpoint(cleanupCtx, lease)
		cancel()
		lease.releasePort()
		if cleanupErr != nil {
			return "", nil, errors.Join(err, cleanupErr)
		}
		return "", nil, err
	}
	if bytes.Contains(raw, []byte("[Fail]")) {
		lease.releasePort()
		return "", nil, errors.New("HARMONY_FORWARD_PUBLISH_REFUSED")
	}
	// Match ListenDeviceEndpoint: canceling the invocation context releases the
	// exact forward even if the caller does not invoke close.
	stopWatcher := context.AfterFunc(ctx, func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = p.closeHarmonyDeviceEndpoint(cleanupCtx, lease)
	})
	closeEndpoint := func(closeCtx context.Context) error {
		err := p.closeHarmonyDeviceEndpoint(closeCtx, lease)
		if err == nil {
			stopWatcher()
		}
		return err
	}
	return "127.0.0.1:" + strconv.Itoa(lease.hostPort), closeEndpoint, nil
}
