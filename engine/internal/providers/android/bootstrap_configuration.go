package android

import (
	"context"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func (p *Provider) verifyConfiguration(ctx context.Context, t *lifecycleTransport, user string, config providers.NativeBootstrap) error {
	apps, err := json.Marshal(config.SystemApps)
	if err != nil {
		return err
	}
	expected := fmt.Sprintf("Row: 0 deviceId=%s, preparationId=%s, systemApps=%s, listenHost=%s, port=%d, commandScript=%s", config.DeviceID, config.PreparationID, apps, config.ListenHost, config.Port, config.CommandScript)
	raw, err := t.shell(ctx, []string{"content", "query", "--user", user, "--uri", "content://dev.vilox.mobile.bootstrap/configuration"})
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(raw)) != expected {
		return errors.New("Android bootstrap configuration does not match the prepared configuration")
	}
	return nil
}
