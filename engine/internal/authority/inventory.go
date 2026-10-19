package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"net"
	"sort"
	"sync"
	"time"
)

// Discovery records presence. It never selects a replacement carrier, retires
// a producer, releases ownership or settles a dispatched input.
func (a *Authority) List(ctx context.Context, refresh bool) ([]contracts.Device, error) {
	if refresh {
		a.discovery.Lock()
		err := a.refreshInventory(ctx)
		a.discovery.Unlock()
		if err != nil {
			return nil, err
		}
	}
	rows, err := a.Store.List(ctx, "device", "")
	if err != nil {
		return nil, err
	}
	result := []contracts.Device{}
	for _, raw := range rows {
		var device contracts.Device
		if err = json.Unmarshal(raw, &device); err != nil {
			return nil, err
		}
		result = append(result, device)
	}
	return result, nil
}

type discoveryResult struct {
	platform string
	devices  []contracts.Device
	err      error
}

func (a *Authority) refreshInventory(ctx context.Context) error {
	results := make(chan discoveryResult, len(a.providers))
	var wg sync.WaitGroup
	for platform, provider := range a.providers {
		wg.Add(1)
		go func(platform string, provider providers.Provider) {
			defer wg.Done()
			bounded, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			devices, err := provider.Discover(bounded)
			results <- discoveryResult{platform, devices, err}
		}(platform, provider)
	}
	wg.Wait()
	close(results)
	for result := range results {
		if err := a.publishInventory(ctx, result); err != nil {
			return err
		}
	}
	return nil
}
func carrierKind(target string) string {
	if host, _, err := net.SplitHostPort(target); err == nil && net.ParseIP(host) != nil {
		return "wifi"
	}
	return "usb"
}
func (a *Authority) publishInventory(ctx context.Context, result discoveryResult) error {
	known, err := a.List(ctx, false)
	if err != nil {
		return err
	}
	groups := map[string][]contracts.Device{}
	for _, found := range result.devices {
		if found.Platform != result.platform || found.PlatformIdentityRef == "" {
			result.err = errors.New("INVENTORY_IDENTITY_UNCONFIRMED")
			break
		}
		groups[found.PlatformIdentityRef] = append(groups[found.PlatformIdentityRef], found)
	}
	for _, device := range known {
		if device.Platform != result.platform {
			continue
		}
		found := groups[device.PlatformIdentityRef]
		delete(groups, device.PlatformIdentityRef)
		if err = a.updateInventoryDevice(ctx, device.DeviceID, found, result.err); err != nil {
			return err
		}
	}
	if result.err != nil {
		return nil
	}
	for _, found := range groups {
		if len(found) == 0 {
			continue
		}
		device := found[0]
		if device.DeviceID == "" {
			device.DeviceID = store.ID("device")
		}
		lock := a.lane(device.DeviceID)
		lock.Lock()
		var exists contracts.Device
		_, readErr := a.Store.Get(ctx, "device", device.DeviceID, &exists)
		if !errors.Is(readErr, store.ErrNotFound) {
			lock.Unlock()
			if readErr != nil {
				return readErr
			}
			continue
		}
		device.Presence = presenceFor(found, nil)
		if device.Readiness == nil {
			device.Readiness = map[string]contracts.Readiness{}
		}
		if device.Capabilities == nil {
			device.Capabilities = map[string]contracts.Capability{}
		}
		device.Control = contracts.DeviceControl{Status: "unprepared", Basis: "native executor has not been prepared", CheckedAt: store.Now()}
		if device.Platform == "fake" {
			device.Control = readyControl(device, "explicit isolated test provider")
		}
		err = a.saveDeviceFacts(ctx, device, nil, "device.presence_changed")
		lock.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}
func presenceFor(found []contracts.Device, discoveryErr error) contracts.DevicePresence {
	presence := contracts.DevicePresence{Status: "present", CheckedAt: store.Now(), Basis: "official platform inventory observed this hardware", Carriers: []contracts.DeviceCarrier{}}
	if discoveryErr != nil {
		presence.Status = "unknown"
		presence.Basis = "platform inventory temporarily unavailable"
		return presence
	}
	if len(found) == 0 {
		presence.Status = "absent"
		presence.Basis = "successful platform enumeration did not contain this hardware"
		return presence
	}
	seen := map[string]bool{}
	for _, d := range found {
		if d.DebugTarget == "" || seen[d.DebugTarget] {
			continue
		}
		seen[d.DebugTarget] = true
		state := "available"
		if d.Readiness["debug"].Status == "needs_setup" {
			state = "needs_setup"
		}
		kind := carrierKind(d.DebugTarget)
		if d.Platform == "ios" {
			kind = "platform"
			for _, carrier := range d.Presence.Carriers {
				if carrier.DebugTarget == d.DebugTarget {
					kind = carrier.Kind
					state = carrier.State
				}
			}
		} else if d.Platform == "fake" {
			kind = "platform"
		}
		presence.Carriers = append(presence.Carriers, contracts.DeviceCarrier{DebugTarget: d.DebugTarget, Kind: kind, State: state})
	}
	sort.Slice(presence.Carriers, func(i, j int) bool { return presence.Carriers[i].DebugTarget < presence.Carriers[j].DebugTarget })
	return presence
}
func (a *Authority) updateInventoryDevice(ctx context.Context, id string, found []contracts.Device, discoveryErr error) error {
	lock := a.lane(id)
	lock.Lock()
	defer lock.Unlock()
	var current contracts.Device
	revision, err := a.Store.Get(ctx, "device", id, &current)
	if err != nil {
		return err
	}
	current.Presence = presenceFor(found, discoveryErr)
	// Neither a new USB alias nor a failed enumeration changes the pinned
	// control binding. A live Wi-Fi executor can survive a missing USB carrier.
	for _, d := range found {
		if d.PlatformIdentityRef != current.PlatformIdentityRef || d.Platform != current.Platform {
			return errors.New("INVENTORY_PLATFORM_IDENTITY_CONFLICT")
		}
		if d.Model != "" && d.Model != "ready" && d.Model != "needs_setup" {
			current.Model = d.Model
		}
		if d.OSVersion != "" && current.OSVersion != "" && d.OSVersion != current.OSVersion {
			current.Fenced = true
			current.Readiness["program"] = contracts.Readiness{Status: "needs_setup", Basis: "platform inventory observed a changed OS; explicit recovery required"}
			for name, capability := range current.Capabilities {
				capability.Status = "unverified"
				capability.Basis = "OS changed"
				current.Capabilities[name] = capability
			}
		}
		if d.OSVersion != "" {
			current.OSVersion = d.OSVersion
		}
	}
	return a.saveDeviceFacts(ctx, current, &revision, "device.presence_changed")
}
func (a *Authority) saveDeviceFacts(ctx context.Context, device contracts.Device, revision *int64, event string) error {
	rows, err := a.Store.List(ctx, "workspace", "")
	if err != nil {
		return err
	}
	scopes := []string{}
	for _, raw := range rows {
		var w contracts.Workspace
		if err = json.Unmarshal(raw, &w); err != nil {
			return err
		}
		scopes = append(scopes, w.WorkspaceID)
	}
	return a.Store.BatchEvents(ctx, []store.Doc{{Kind: "device", ID: device.DeviceID, Value: device, Expected: revision}}, event, device.DeviceID, nil, scopes)
}
