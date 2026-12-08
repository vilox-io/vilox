package android

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func (p *Provider) SetDeviceProxy(ctx context.Context, d contracts.Device, address string) error {
	proxy := address
	if _, err := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "shell", "settings", "put", "global", "http_proxy", proxy},
		Timeout: 10 * time.Second,
	}); err != nil {
		return err
	}
	raw, err := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "shell", "settings", "get", "global", "http_proxy"},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(raw)) != proxy {
		return errors.New("ANDROID_PROXY_NOT_APPLIED")
	}
	return nil
}

func (p *Provider) ClearDeviceProxy(ctx context.Context, d contracts.Device) error {
	_, err := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "shell", "settings", "put", "global", "http_proxy", ":0"},
		Timeout: 10 * time.Second,
	})
	return err
}
