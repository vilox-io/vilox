package providers

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"dev.vilox/engine/internal/proxyroute"
)

// A prepared Harmony session publishes two fixed device listeners through one
// host forward each. Both belong to the preparation that created them.
const (
	HarmonyNativeDevicePort = 37191
	HarmonyUiTestDevicePort = 37192
)

type preparedForward struct {
	target string
	host   int
	device int
}

// forwardOwner keeps the routes one Engine process published. It lives on the
// registry so a per-transport PlatformProvider copy reaches the same routes.
type forwardOwner struct {
	mu       sync.Mutex
	forwards map[string][]preparedForward
}

// HDCInventory reads this device's forward table. HDC's host forward namespace
// is shared, so callers always match the full tuple before removing anything.
func (p *PlatformProvider) HDCInventory(ctx context.Context, target string) ([]proxyroute.Mapping, error) {
	raw, err := Run(ctx, Command{Tool: p.Tool, Args: []string{"-t", target, "fport", "ls"}, Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	if len(raw) >= 4<<20 {
		return nil, errors.New("HARMONY_PROXY_REVERSE_INVENTORY_INCOMPLETE")
	}
	return proxyroute.HDCInventory(raw, target)
}

// ForwardHarmony replaces the session's forward to one fixed device port. A
// preparation that replaces an earlier session owns the earlier route's
// removal, so routes to the same device port are dropped before publishing.
func (p *PlatformProvider) ForwardHarmony(ctx context.Context, deviceID, target string, host, device int) error {
	if p.Name != "harmony" {
		return errors.New("FORWARD_PLATFORM_UNSUPPORTED")
	}
	rows, err := p.HDCInventory(ctx, target)
	if err != nil {
		return err
	}
	deviceNode := "tcp:" + strconv.Itoa(device)
	for _, row := range rows {
		if row.Target == target && row.Direction == "forward" && row.Second == deviceNode {
			if _, err := Run(ctx, Command{Tool: p.Tool, Args: []string{"-t", target, "fport", "rm", row.First, row.Second}, Timeout: 10 * time.Second}); err != nil {
				return err
			}
		}
	}
	if _, err := Run(ctx, Command{Tool: p.Tool, Args: []string{"-t", target, "fport", "tcp:" + strconv.Itoa(host), deviceNode}}); err != nil {
		return err
	}
	p.rememberForward(deviceID, preparedForward{target: target, host: host, device: device})
	return nil
}

// ReleaseHarmonyForwards ends every prepared route this process published. It
// runs when the provider closes, which is the end of the sessions that own them.
func (p *PlatformProvider) ReleaseHarmonyForwards(ctx context.Context) error {
	owner := &p.Registry.forwards
	owner.mu.Lock()
	forwards := owner.forwards
	owner.forwards = nil
	owner.mu.Unlock()
	var result error
	for _, bindings := range forwards {
		for _, binding := range bindings {
			result = errors.Join(result, p.releaseForward(ctx, binding))
		}
	}
	return result
}

func (p *PlatformProvider) releaseForward(ctx context.Context, binding preparedForward) error {
	node := "tcp:" + strconv.Itoa(binding.device)
	_, err := Run(ctx, Command{Tool: p.Tool, Args: []string{"-t", binding.target, "fport", "rm", "tcp:" + strconv.Itoa(binding.host), node}, Timeout: 10 * time.Second})
	return err
}

func (p *PlatformProvider) rememberForward(deviceID string, binding preparedForward) {
	owner := &p.Registry.forwards
	owner.mu.Lock()
	if owner.forwards == nil {
		owner.forwards = map[string][]preparedForward{}
	}
	// ForwardHarmony removed every earlier route to this device port before
	// publishing the replacement, so the earlier binding no longer owns one.
	kept := owner.forwards[deviceID][:0]
	for _, existing := range owner.forwards[deviceID] {
		if existing.target == binding.target && existing.device == binding.device {
			continue
		}
		kept = append(kept, existing)
	}
	owner.forwards[deviceID] = append(kept, binding)
	owner.mu.Unlock()
}
