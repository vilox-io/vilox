package authority

import (
	"context"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/occupy"
	"dev.vilox/engine/internal/providers"
)

// Authority is the Engine's device and App control surface. Devices are read
// from the platform on each call; only the current process's prepared
// execution connection and occupancy are remembered.
type Authority struct {
	mu           sync.Mutex
	providers    map[string]providers.Provider
	occupancy    *occupy.Table
	aliases      map[string]string
	prepared     map[string]contracts.Device
	preparedWorkspace map[string]string
	proxyPlanner func(contracts.Device) (contracts.DeviceProxy, bool)
	caReadiness  func(context.Context, contracts.Device) contracts.Readiness
	SaveAlias    func(ctx context.Context, deviceID, name string) error
	Emit         func(event map[string]any)
}

func New(ps []providers.Provider) *Authority {
	byPlatform := make(map[string]providers.Provider, len(ps))
	for _, provider := range ps {
		byPlatform[provider.Platform()] = provider
	}
	return &Authority{
		providers: byPlatform,
		occupancy: occupy.New(),
		aliases:   map[string]string{},
		prepared:  map[string]contracts.Device{},
		preparedWorkspace: map[string]string{},
	}
}

func (a *Authority) SetProxyPlanner(plan func(contracts.Device) (contracts.DeviceProxy, bool)) {
	a.mu.Lock()
	a.proxyPlanner = plan
	a.mu.Unlock()
}

// SetCAReadiness wires the capture CA probe into the device projection. The
// Authority itself does not own the CA or the platform tools.
func (a *Authority) SetCAReadiness(probe func(context.Context, contracts.Device) contracts.Readiness) {
	a.mu.Lock()
	a.caReadiness = probe
	a.mu.Unlock()
}

func (a *Authority) SetAliases(aliases map[string]string) {
	a.mu.Lock()
	for id, name := range aliases {
		a.aliases[id] = name
	}
	a.mu.Unlock()
}

func stableDeviceID(platform, identityRef string) string {
	return "device_" + digest.Hash([]byte(platform + ":" + identityRef))[:32]
}
