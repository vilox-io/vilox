package android

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

// ConfirmAppAbsent reads the device process inventory on one pinned hardware
// transport. A package process means the app is still running.
func (p *Provider) ConfirmAppAbsent(ctx context.Context, d contracts.Device, app string) (string, error) {
	if d.Platform != "android" || !strings.Contains(app, ".") {
		return "", errors.New("ANDROID_APP_ABSENT_SCOPE_INVALID")
	}
	transport, err := p.pinLifecycleTransport(ctx, d)
	if err != nil {
		return "", err
	}
	raw, err := transport.shell(ctx, []string{"ps", "-A", "-o", "PID,NAME"})
	if err != nil {
		return "", err
	}
	if androidProcessPresent(raw, app) {
		return "", errors.New("ANDROID_APP_PRESENT")
	}
	if err = transport.verify(ctx); err != nil {
		return "", err
	}
	return "android-app-absent:" + app + ":" + digest.Hash(raw), nil
}

// A package's processes are named exactly after it, or use the package as a
// process prefix (for isolated or service lanes). Anything else is not the App.
func androidProcessPresent(raw []byte, app string) bool {
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := fields[len(fields)-1]
		if name == app || strings.HasPrefix(name, app+":") {
			return true
		}
	}
	return false
}
