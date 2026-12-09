package ios

import (
	"context"
	"errors"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// iOS simulators expose their keychain to the host through simctl, so the
// capture CA is imported directly as a trusted root. A physical device keeps
// its trust store behind a user-confirmed install that no host command can
// complete, so the call reports installed=false and the user installs the
// profile manually.
func (p *Provider) InstallDeviceCA(ctx context.Context, d contracts.Device, caPath string) (bool, error) {
	if d.DebugTarget == "" {
		return false, errors.New("IOS_SIMULATOR_REQUIRED")
	}
	if d.Kind != "simulator" {
		return false, nil
	}
	_, err := providers.Run(ctx, providers.Command{
		Tool: p.Tool, Args: []string{"simctl", "keychain", d.DebugTarget, "add-root-cert", caPath}, Timeout: 30 * time.Second,
	})
	if err != nil {
		return false, err
	}
	return true, nil
}
