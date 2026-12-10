package authority

import (
	"context"
	"sync"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/digest"
	"github.com/vilox-io/vilox/engine/internal/occupy"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// Authority is the Engine's device and App control surface. Devices are read
// from the platform on each call; only the current process's prepared
// execution connection and occupancy are remembered.
type Authority struct {
	mu              sync.Mutex
	providers       map[string]providers.Provider
	occupancy       *occupy.Table
	runObservations func(deviceID string) (RunObservation, bool)
	aliases         map[string]string
	prepared        map[string]contracts.Device
	prepareScopes   map[string]string
	prepareLocks    map[string]*sync.Mutex
	proxyPlanner    func(contracts.Device) (contracts.DeviceProxy, bool)
	caReadiness     func(context.Context, contracts.Device) contracts.Readiness
	SaveAlias       func(ctx context.Context, deviceID, name string) error
	Emit            func(event map[string]any)
}

func New(ps []providers.Provider) *Authority {
	byPlatform := make(map[string]providers.Provider, len(ps))
	for _, provider := range ps {
		byPlatform[provider.Platform()] = provider
	}
	return &Authority{
		providers:     byPlatform,
		occupancy:     occupy.New(),
		aliases:       map[string]string{},
		prepared:      map[string]contracts.Device{},
		prepareScopes: map[string]string{},
		prepareLocks:  map[string]*sync.Mutex{},
	}
}

// rememberPreparationWorkspace records which workspace ordered this device's
// preparation. Runner-death recovery replays that exact scope instead of
// inventing one: the rebuild's progress events and record belong to the same
// origin as the preparation they replace.
func (a *Authority) rememberPreparationWorkspace(deviceID, workspaceID string) {
	if workspaceID == "" {
		return
	}
	a.mu.Lock()
	a.prepareScopes[deviceID] = workspaceID
	a.mu.Unlock()
}

func (a *Authority) preparationWorkspace(deviceID string) (string, bool) {
	a.mu.Lock()
	workspace, ok := a.prepareScopes[deviceID]
	a.mu.Unlock()
	return workspace, ok
}

// PrepareLock serializes preparation and preparation checks for one device.
// The occupancy kinds separate writers from observers, but they cannot
// express "a preparation in progress must not be read as a prepared session"
// — the session fields land in the prepared map only at the end, so a run
// verifying mid-install would see nothing yet and fail a device that is one
// step from ready, or worse, read a half-written session. The mutex is the
// fence both sides share.
func (a *Authority) PrepareLock(deviceID string) *sync.Mutex {
	a.mu.Lock()
	defer a.mu.Unlock()
	lock, ok := a.prepareLocks[deviceID]
	if !ok {
		lock = &sync.Mutex{}
		a.prepareLocks[deviceID] = lock
	}
	return lock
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

// SetRunObservationProvider wires the execution owner's current in-memory
// observation evidence into manual device observation. The Authority owns the
// occupancy fact; the run executor owns the frames it validated.
func (a *Authority) SetRunObservationProvider(provider func(deviceID string) (RunObservation, bool)) {
	a.mu.Lock()
	a.runObservations = provider
	a.mu.Unlock()
}

func (a *Authority) runObservation(deviceID string) (RunObservation, bool) {
	a.mu.Lock()
	provider := a.runObservations
	a.mu.Unlock()
	if provider == nil {
		return RunObservation{}, false
	}
	return provider(deviceID)
}

func stableDeviceID(platform, identityRef string) string {
	return "device_" + digest.Hash([]byte(platform + ":" + identityRef))[:32]
}
