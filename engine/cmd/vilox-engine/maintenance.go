package main

import (
	"context"
	"encoding/json"
	"time"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
)

// maintain retires only eligible historical data. Its caller cancels and joins
// this loop before closing the store or domain services.
func maintain(ctx context.Context, db *store.Store, a *authority.Authority, ev *evidence.Store, n *netplane.Netplane) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	refresh := time.NewTicker(3 * time.Second)
	defer refresh.Stop()
	ticks := 0
	var requestCursor int64
	for {
		select {
		case <-ctx.Done():
			return
		case <-refresh.C:
			_, _ = a.List(ctx, true)
		case now := <-ticker.C:
			a.SweepManual(ctx, now)
			if next, err := db.CompactRequests(ctx, now, requestCursor); err == nil {
				requestCursor = next
			}
			ticks++
			if ticks%6 == 0 {
				workspaces, err := db.List(ctx, "workspace", "")
				if err == nil {
					for _, raw := range workspaces {
						var workspace contracts.Workspace
						if json.Unmarshal(raw, &workspace) == nil {
							if err = ev.Collect(ctx, workspace.WorkspaceID, now); err != nil {
								_ = db.Append(ctx, workspace.WorkspaceID, "evidence.retention_requires_attention", workspace.WorkspaceID, map[string]any{"reason": "retention or quota maintenance unavailable"})
							}

						}
					}
				}
			}
		}
	}
}
