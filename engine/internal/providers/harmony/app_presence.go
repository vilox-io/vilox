package harmony

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

// ConfirmAppAbsent reads the complete device process inventory twice on one
// pinned hardware carrier and proves the target bundle has no running process.
// The hardware identity is verified before and after each read, so a carrier
// swap mid-observation cannot fabricate absence. The proof binds the exact
// inventory bytes; it is positive evidence about right now, never a claim
// about what any historical command did.
func (p *Provider) ConfirmAppAbsent(ctx context.Context, d contracts.Device, app string) (string, error) {
	if d.Platform != "harmony" || !strings.Contains(app, ".") {
		return "", errors.New("HARMONY_APP_ABSENT_SCOPE_INVALID")
	}
	if err := p.verifyDeviceIdentity(ctx, d); err != nil {
		return "", err
	}
	readInventory := func() ([]byte, map[int]string, error) {
		raw, err := p.shell(ctx, d, []string{"ps", "-A", "-o", "PID,NAME"})
		if err != nil {
			return nil, nil, err
		}
		rows, err := completeProcessTable(raw)
		return raw, rows, err
	}
	rawBefore, rows, err := readInventory()
	if err != nil {
		return "", err
	}
	if processNamePresent(rows, app) {
		return "", errors.New("HARMONY_APP_PRESENT")
	}
	if err := p.verifyDeviceIdentity(ctx, d); err != nil {
		return "", err
	}
	rawAfter, rows, err := readInventory()
	if err != nil {
		return "", err
	}
	if processNamePresent(rows, app) {
		return "", errors.New("HARMONY_APP_PRESENT")
	}
	if err := p.verifyDeviceIdentity(ctx, d); err != nil {
		return "", err
	}
	proof := "harmony-app-absent:" + app + ":" + digest.Hash(rawBefore) + ":" + digest.Hash(rawAfter)
	return proof, nil
}

// A bundle's processes are named exactly after it, or use the bundle as a
// process-group prefix. Anything else is not that App.
func processNamePresent(rows map[int]string, app string) bool {
	for _, name := range rows {
		if name == app || strings.HasPrefix(name, app+":") {
			return true
		}
	}
	return false
}
