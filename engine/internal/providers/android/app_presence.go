package android

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

// ConfirmAppAbsent reads the complete device process inventory twice on one
// pinned hardware transport and proves the target package has no running
// process. The transport's hardware and boot identity is verified around each
// read, so a carrier swap mid-observation cannot fabricate absence. The proof
// binds the exact inventory bytes; it is positive evidence about right now,
// never a claim about what any historical command did.
func (p *Provider) ConfirmAppAbsent(ctx context.Context, d contracts.Device, app string) (string, error) {
	if d.Platform != "android" || !strings.Contains(app, ".") {
		return "", errors.New("ANDROID_APP_ABSENT_SCOPE_INVALID")
	}
	transport, err := p.pinLifecycleTransport(ctx, d)
	if err != nil {
		return "", err
	}
	readInventory := func() ([]byte, error) {
		return transport.shell(ctx, []string{"ps", "-A", "-o", "PID,NAME"})
	}
	rawBefore, err := readInventory()
	if err != nil {
		return "", err
	}
	if androidProcessPresent(rawBefore, app) {
		return "", errors.New("ANDROID_APP_PRESENT")
	}
	if err = transport.verify(ctx); err != nil {
		return "", err
	}
	rawAfter, err := readInventory()
	if err != nil {
		return "", err
	}
	if androidProcessPresent(rawAfter, app) {
		return "", errors.New("ANDROID_APP_PRESENT")
	}
	if err = transport.verify(ctx); err != nil {
		return "", err
	}
	return "android-app-absent:" + app + ":" + digest.Hash(rawBefore) + ":" + digest.Hash(rawAfter), nil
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
