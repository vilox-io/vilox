package android

import (
	"context"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func (p *Provider) verifyConfiguration(ctx context.Context, t *lifecycleTransport, user string, config providers.NativeBootstrap) error {
	apps, err := json.Marshal(config.AllowedApps)
	if err != nil {
		return err
	}
	expected := fmt.Sprintf("Row: 0 deviceId=%s, preparationId=%s, allowedApps=%s, listenHost=%s, port=%d, commandScript=%s", config.DeviceID, config.PreparationID, apps, config.ListenHost, config.Port, config.CommandScript)
	raw, err := t.shell(ctx, []string{"content", "query", "--user", user, "--uri", "content://dev.vilox.mobile.bootstrap/configuration"})
	if err != nil || strings.TrimSpace(string(raw)) != expected {
		return errors.New("ANDROID_CONFIGURATION_CHANGED_OR_UNCONFIRMED")
	}
	return nil
}
