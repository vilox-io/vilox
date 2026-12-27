package deviceendpoint

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/extensions"
)

const endpointCleanupTimeout = 15 * time.Second

// Manager owns the device endpoints opened for plugin invocations. A lease
// belongs to one invocation and is released when that invocation ends or when
// the Engine closes.
type Manager struct {
	mu        sync.Mutex
	providers map[string]providers.Provider
	active    map[*Lease]struct{}
	opening   int
	opensDone chan struct{}
	closed    bool
}

// Lease owns the endpoints opened by one Open call.
type Lease struct {
	manager *Manager
	mu      sync.Mutex
	closers []func(context.Context) error
	closed  bool
}

func New(providersByPlatform map[string]providers.Provider) *Manager {
	copied := make(map[string]providers.Provider, len(providersByPlatform))
	for platform, provider := range providersByPlatform {
		copied[platform] = provider
	}
	return &Manager{
		providers: copied,
		active:    map[*Lease]struct{}{},
	}
}

// Open establishes every device endpoint declared by an action and returns the
// host-owned plugin input fragment. The caller must close the returned lease on
// every exit path.
func (m *Manager) Open(ctx context.Context, device contracts.Device, definitions []extensions.DeviceEndpoint) (*Lease, map[string]any, error) {
	if len(definitions) == 0 {
		return nil, nil, nil
	}
	if m == nil {
		return nil, nil, errors.New("DEVICE_ENDPOINT_MANAGER_UNAVAILABLE")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if !m.beginOpen() {
		return nil, nil, errors.New("ENGINE_STOPPING")
	}
	lease, injected, err := m.open(ctx, device, definitions)
	m.endOpen(lease)
	if err != nil {
		return nil, nil, err
	}
	return lease, injected, nil
}

func (m *Manager) beginOpen() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	if m.opening == 0 {
		m.opensDone = make(chan struct{})
	}
	m.opening++
	return true
}

func (m *Manager) endOpen(lease *Lease) {
	m.mu.Lock()
	if lease != nil {
		m.active[lease] = struct{}{}
	}
	m.opening--
	if m.opening == 0 {
		close(m.opensDone)
		m.opensDone = nil
	}
	m.mu.Unlock()
}

func (m *Manager) open(ctx context.Context, device contracts.Device, definitions []extensions.DeviceEndpoint) (*Lease, map[string]any, error) {
	provider := m.providers[device.Platform]
	opener, ok := provider.(providers.DeviceEndpointOpener)
	if provider == nil || !ok {
		return nil, nil, errors.New("DEVICE_ENDPOINT_UNSUPPORTED")
	}
	closers := make([]func(context.Context) error, 0, len(definitions))
	endpoints := make(map[string]any, len(definitions))
	for _, definition := range definitions {
		address, closer, err := opener.OpenDeviceEndpoint(ctx, device, definition.Port)
		if err == nil && (address == "" || closer == nil) {
			if closer != nil {
				closers = append(closers, closer)
			}
			err = errors.New("DEVICE_ENDPOINT_INVALID")
		}
		if err != nil {
			if len(closers) == 0 {
				return nil, nil, err
			}
			lease := &Lease{manager: m, closers: closers}
			cleanup, cancel := cleanupContext(ctx)
			cleanupErr := lease.closeContext(cleanup)
			cancel()
			if cleanupErr == nil {
				return nil, nil, err
			}
			// Keep ownership of a partial endpoint that could not be removed so
			// Engine shutdown can make another cleanup attempt.
			return lease, nil, errors.Join(err, cleanupErr)
		}
		closers = append(closers, closer)
		endpoints[definition.Name] = map[string]any{
			"protocol": definition.Protocol,
			"address":  address,
		}
	}
	return &Lease{manager: m, closers: closers}, map[string]any{"endpoints": endpoints}, nil
}

func cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(ctx), endpointCleanupTimeout)
}

func (m *Manager) remove(lease *Lease) {
	m.mu.Lock()
	delete(m.active, lease)
	m.mu.Unlock()
}

// Close releases this lease's endpoints. It uses its own cleanup deadline so
// cancellation of the plugin invocation does not skip resource release.
func (l *Lease) Close() error {
	if l == nil {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.Background(), endpointCleanupTimeout)
	defer cancel()
	return l.closeContext(cleanup)
}

func (l *Lease) closeContext(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	var result error
	for index := len(l.closers) - 1; index >= 0; index-- {
		if l.closers[index] == nil {
			continue
		}
		if err := l.closers[index](ctx); err != nil {
			result = errors.Join(result, err)
		} else {
			// A sibling can fail and keep this lease active until shutdown.
			l.closers[index] = nil
		}
	}
	if result == nil {
		l.closed = true
		l.manager.remove(l)
	}
	return result
}

// CloseAll stops new endpoints and releases every lease still owned by this
// Engine. Calls are safe during shutdown and may be repeated.
func (m *Manager) CloseAll(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	m.closed = true
	opensDone := m.opensDone
	m.mu.Unlock()
	if opensDone != nil {
		select {
		case <-opensDone:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	m.mu.Lock()
	leases := make([]*Lease, 0, len(m.active))
	for lease := range m.active {
		leases = append(leases, lease)
	}
	m.mu.Unlock()
	var result error
	for _, lease := range leases {
		result = errors.Join(result, lease.closeContext(ctx))
	}
	return result
}
