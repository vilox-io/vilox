package harmony

import (
	"context"
	"errors"
	"time"

	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/proxyroute"
)

func (p *Provider) proxyInventory(ctx context.Context, target string) ([]proxyroute.Mapping, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", target, "fport", "ls"}, Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	return proxyroute.HDCInventory(raw, target)
}

// `fport rm` is tuple-based and also removes reverse tasks, so an identical
// non-forward tuple would be deleted instead of this device's forward.
func streamForwardPresent(rows []proxyroute.Mapping, target, local, remote string) (bool, error) {
	found := false
	for _, row := range rows {
		if row.First != local {
			continue
		}
		if row.Second == remote && row.Direction != "forward" {
			return false, errors.New("HARMONY_FORWARD_DIRECTION_AMBIGUOUS")
		}
		if row.Direction == "forward" && row.Target == target && row.Second == remote {
			found = true
		}
	}
	return found, nil
}
