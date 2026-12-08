package android

import (
	"context"
	"errors"
	"strconv"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func (p *Provider) nativeProcessIdentity(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport, pid string) error {
	user := providers.BindingString(r, "androidUserId")
	if !canonicalDecimal(user, 32, false) || !canonicalDecimal(pid, 32, true) {
		return errors.New("invalid Android native process binding")
	}
	inventory, err := nativeProcessInventory(ctx, transport)
	if err != nil {
		return err
	}
	found := false
	userID, _ := strconv.ParseUint(user, 10, 32)
	for _, item := range inventory {
		uid, _ := strconv.ParseUint(item.uid, 10, 32)
		if item.pid == pid && item.name == "dev.vilox.mobile" && uid/100000 == userID {
			found = true
		}
	}
	if !found {
		return errors.New("Android native process identity not found")
	}
	raw, err := transport.shell(ctx, []string{"cat", "/proc/" + pid + "/stat"})
	if err != nil {
		return err
	}
	if _, err = sourceProcessBirth(raw, pid); err != nil {
		return err
	}
	return nil
}
