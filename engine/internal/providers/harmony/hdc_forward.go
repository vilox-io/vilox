package harmony

import (
	"context"
	"errors"
	"time"

	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/proxyroute"
)

func (p *Provider) proxyInventory(ctx context.Context, target string) ([]proxyroute.Mapping, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", target, "fport", "ls"}, Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	if len(raw) >= 4<<20 {
		return nil, errors.New("HARMONY_PROXY_REVERSE_INVENTORY_INCOMPLETE")
	}
	return proxyroute.HDCInventory(raw, target)
}

// HDC's host forward namespace is shared by every selected device. Removal is
// tuple-based, so an identical non-forward tuple makes removal unsafe.
func streamForwardPresent(rows []proxyroute.Mapping, target, local, remote string) (bool, error) {
	found := false
	for _, row := range rows {
		if row.Target == target && row.First == local && row.Second == remote && row.Direction != "forward" {
			return false, errors.New("HARMONY_FORWARD_DIRECTION_AMBIGUOUS")
		}
		if row.Direction != "forward" || row.First != local {
			continue
		}
		if found || row.Target != target || row.Second != remote {
			return false, errors.New("HARMONY_FORWARD_OWNER_MISMATCH")
		}
		found = true
	}
	return found, nil
}
