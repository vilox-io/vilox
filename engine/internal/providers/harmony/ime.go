package harmony

import (
	"context"
	"errors"
	"strings"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

const viloxIMEID = "dev.vilox.mobile"

type imeSessions struct {
	sync.Mutex
	previous map[string]string
}

func currentIME(raw []byte) (string, error) {
	const prefix = "The current input method is: "
	value := strings.TrimSpace(string(raw))
	value, ok := strings.CutPrefix(value, prefix)
	if !ok {
		return "", errors.New("HARMONY_IME_CURRENT_UNRECOGNIZED")
	}
	bundle, _, ok := strings.Cut(value, ",")
	if !ok || strings.TrimSpace(bundle) == "" {
		return "", errors.New("HARMONY_IME_CURRENT_UNRECOGNIZED")
	}
	return strings.TrimSpace(bundle), nil
}

func (p *Provider) enableViloxIME(ctx context.Context, d contracts.Device) (string, error) {
	raw, err := p.shell(ctx, d, []string{"ime", "-g"})
	if err != nil {
		return "", err
	}
	previous, err := currentIME(raw)
	if err != nil {
		return "", err
	}
	if _, err = p.shell(ctx, d, []string{"ime", "-e", viloxIMEID}); err != nil {
		return "", err
	}
	if _, err = p.shell(ctx, d, []string{"ime", "-s", viloxIMEID}); err != nil {
		return "", err
	}
	return previous, nil
}

func (p *Provider) restoreIME(ctx context.Context, d contracts.Device, previous string) error {
	previous = strings.TrimSpace(previous)
	if previous == "" || previous == viloxIMEID {
		return nil
	}
	_, err := p.shell(ctx, d, []string{"ime", "-s", previous})
	return err
}

func (p *Provider) startSessionIME(ctx context.Context, d contracts.Device) error {
	previous, err := p.enableViloxIME(ctx, d)
	if err != nil {
		return err
	}
	p.ime.Lock()
	defer p.ime.Unlock()
	if p.ime.previous == nil {
		p.ime.previous = map[string]string{}
	}
	if _, ok := p.ime.previous[d.DeviceID]; !ok {
		p.ime.previous[d.DeviceID] = previous
	}
	return nil
}

func (p *Provider) endSessionIME(ctx context.Context, d contracts.Device) error {
	p.ime.Lock()
	previous, ok := p.ime.previous[d.DeviceID]
	p.ime.Unlock()
	if !ok {
		return nil
	}
	if err := p.restoreIME(ctx, d, previous); err != nil {
		return err
	}
	p.ime.Lock()
	if p.ime.previous[d.DeviceID] == previous {
		delete(p.ime.previous, d.DeviceID)
	}
	p.ime.Unlock()
	return nil
}

func (p *Provider) ConnectPrepared(ctx context.Context, r contracts.PreparationRecord, index int, endpoint string) (providers.PreparationResult, error) {
	result, err := p.PlatformProvider.ConnectPrepared(ctx, r, index, endpoint)
	if err != nil {
		return result, err
	}
	if err = p.startSessionIME(ctx, result.Device); err != nil {
		return result, err
	}
	return result, nil
}

func (p *Provider) OpenSession(ctx context.Context, d contracts.Device) (contracts.NativeHello, error) {
	hello, err := p.PlatformProvider.OpenSession(ctx, d)
	if err != nil {
		return hello, err
	}
	if err = p.startSessionIME(ctx, d); err != nil {
		return hello, err
	}
	return hello, nil
}

func nativeSessionEnded(state string) bool {
	return state == "stopped" || state == "restart_required"
}

func (p *Provider) StopSession(ctx context.Context, d contracts.Device) (contracts.NativeSessionStopResult, error) {
	result, err := p.PlatformProvider.StopSession(ctx, d)
	if err != nil {
		return result, err
	}
	if nativeSessionEnded(result.State) {
		err = p.endSessionIME(ctx, d)
	}
	return result, err
}

func (p *Provider) SessionStatus(ctx context.Context, d contracts.Device) (contracts.NativeExecutionStatus, error) {
	result, err := p.PlatformProvider.SessionStatus(ctx, d)
	if err != nil {
		return result, err
	}
	if nativeSessionEnded(result.State) {
		err = p.endSessionIME(ctx, d)
	}
	return result, err
}
