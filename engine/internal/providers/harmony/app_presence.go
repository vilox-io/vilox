package harmony

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

// ConfirmAppAbsent reads the device process inventory and reports whether the
// target bundle has a running process.
func (p *Provider) ConfirmAppAbsent(ctx context.Context, d contracts.Device, app string) (string, error) {
	if d.Platform != "harmony" || !strings.Contains(app, ".") {
		return "", errors.New("HARMONY_APP_ABSENT_SCOPE_INVALID")
	}
	raw, err := p.shell(ctx, d, []string{"ps", "-A", "-o", "PID,NAME"})
	if err != nil {
		return "", err
	}
	rows, err := completeProcessTable(raw)
	if err != nil {
		return "", err
	}
	if processNamePresent(rows, app) {
		return "", errors.New("HARMONY_APP_PRESENT")
	}
	return "harmony-app-absent:" + app + ":" + digest.Hash(raw), nil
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
