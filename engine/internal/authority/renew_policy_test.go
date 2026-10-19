package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"testing"
	"time"
)

func TestRenewRequiresSameCurrentOwnerEpochAndUnfencedDevice(t *testing.T) {
	for _, change := range []string{"owner", "epoch", "fenced", "needs_attention", "other_principal"} {
		t.Run(change, func(t *testing.T) {
			a, _, h := setup(t)
			ctx := context.Background()
			d, err := a.Device(ctx, h.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			owner := h.PrincipalID
			switch change {
			case "owner":
				d.HoldID = "hold_someone_else"
			case "epoch":
				d.Epoch = "2"
			case "fenced":
				d.Fenced = true
			case "needs_attention":
				h.State = "needs_attention"
			case "other_principal":
				owner = "another-principal"
			}
			if err = a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
				t.Fatal(err)
			}
			if err = a.Store.Put(ctx, "hold", h.HoldID, "w", h); err != nil {
				t.Fatal(err)
			}
			before := h.ExpiresAt
			if err = a.Renew(ctx, "w", h.HoldID, owner); err == nil {
				t.Fatal("stale, fenced or foreign hold renewed")
			}
			var saved contracts.Hold
			_, _ = a.Store.Get(ctx, "hold", h.HoldID, &saved)
			if saved.ExpiresAt != before {
				t.Fatal("denied renewal changed TTL")
			}
		})
	}
}

func TestRenewCannotReviveExpiredGraceButCanResumeWithinGrace(t *testing.T) {
	for _, test := range []struct {
		name, state string
		offset      time.Duration
		allowed     bool
	}{
		{"active expired beyond grace", "active", -6 * time.Minute, false},
		{"offline expired", "offline_hold", -time.Second, false},
		{"active within grace", "active", -4 * time.Minute, true},
		{"offline within grace", "offline_hold", time.Minute, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			a, _, h := setup(t)
			ctx := context.Background()
			h.State = test.state
			h.ExpiresAt = time.Now().Add(test.offset).UTC().Format(time.RFC3339Nano)
			if err := a.Store.Put(ctx, "hold", h.HoldID, "w", h); err != nil {
				t.Fatal(err)
			}
			err := a.Renew(ctx, "w", h.HoldID, h.PrincipalID)
			if (err == nil) != test.allowed {
				t.Fatal("wrong grace result", err)
			}
			var saved contracts.Hold
			_, _ = a.Store.Get(ctx, "hold", h.HoldID, &saved)
			if test.allowed {
				deadline, err := time.Parse(time.RFC3339Nano, saved.ExpiresAt)
				if err != nil || saved.State != "active" || !deadline.After(time.Now()) {
					t.Fatal("valid resume did not renew bounded TTL")
				}
			} else if saved.ExpiresAt != h.ExpiresAt || saved.State != h.State {
				t.Fatal("expired state was revived")
			}
		})
	}
}
