package authority

import (
	"context"
	"errors"
	"sync"
	"time"

	mobile "github.com/vilox-io/vilox-device"
	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/occupy"
)

type preparedSession struct {
	contracts.Device
	input        providers.Preparation
	launcherExit providers.LauncherExit
}

// Authority is the Engine's device and App control surface. Devices are read
// from the platform on each call; only the current process's prepared
// execution connection and occupancy are remembered.
type Authority struct {
	mu              sync.Mutex
	providers       map[string]providers.Provider
	occupancy       *occupy.Table
	runObservations func(deviceID string) (RunObservation, bool)
	aliases         map[string]string
	prepared        map[string]preparedSession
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
		providers:    byPlatform,
		occupancy:    occupy.New(),
		aliases:      map[string]string{},
		prepared:     map[string]preparedSession{},
		prepareLocks: map[string]*sync.Mutex{},
	}
}

func (a *Authority) preparationWorkspace(deviceID string) (string, bool) {
	a.mu.Lock()
	workspace := a.prepared[deviceID].input.WorkspaceID
	a.mu.Unlock()
	return workspace, workspace != ""
}

// DetachWorkspacePrepared drops this Engine's prepared connections owned by a
// removed workspace. It is mutual exclusion with actual device use through the
// same preparation lock and Execute occupancy as preparation itself. This is
// not an unprepare feature and does not uninstall device executors; it only
// releases process-owned transports and launchers, matching the ownership an
// Engine exit would have released.
func (a *Authority) DetachWorkspacePrepared(ctx context.Context, workspace string) error {
	if a == nil || workspace == "" {
		return nil
	}
	a.mu.Lock()
	deviceIDs := make([]string, 0, len(a.prepared))
	for deviceID, prepared := range a.prepared {
		if prepared.input.WorkspaceID == workspace {
			deviceIDs = append(deviceIDs, deviceID)
		}
	}
	a.mu.Unlock()
	for _, deviceID := range deviceIDs {
		lock := a.PrepareLock(deviceID)
		lock.Lock()
		release, err := a.holdDeviceExecute(deviceID, "workspace.remove")
		if err != nil {
			lock.Unlock()
			return err
		}
		a.mu.Lock()
		prepared, exists := a.prepared[deviceID]
		a.mu.Unlock()
		var result error
		if exists && prepared.input.WorkspaceID == workspace {
			// Unbind removes the connection even if closing it reports an error.
			a.InvalidateSession(prepared.Device)
			result = releasePrepared(ctx, nativeRegistry(a.providers[prepared.Platform]), prepared.Device)
			if result == nil {
				a.mu.Lock()
				if current, still := a.prepared[deviceID]; still && current.PreparationID == prepared.PreparationID {
					delete(a.prepared, deviceID)
				}
				a.mu.Unlock()
			}
		}
		release()
		lock.Unlock()
		if result != nil {
			return result
		}
	}
	return nil
}

func nativeRegistry(provider providers.Provider) *providers.AgentRegistry {
	if p, ok := provider.(interface {
		NativeRegistry() *providers.AgentRegistry
	}); ok {
		return p.NativeRegistry()
	}
	return nil
}

func launcherKey(d contracts.Device) string {
	return providers.ProcessKey(contracts.PreparationRecord{BaseDevice: d, DeviceID: d.DeviceID, PreparationID: d.PreparationID})
}

// Called under the preparation mutex and device lease. The registry and
// launcher pool are shared by devices in other workspaces.
func releasePrepared(ctx context.Context, registry *providers.AgentRegistry, d contracts.Device) error {
	if registry == nil {
		return nil
	}
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err := registry.Unbind(closeCtx, d.DeviceID)
	if registry.Processes != nil {
		err = errors.Join(err, registry.Processes.StopAndWait(closeCtx, launcherKey(d)))
	}
	return err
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
	return mobile.StableDeviceID(platform, identityRef)
}
