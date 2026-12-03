package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"strconv"
	"strings"
	"time"
)

// A network address can be reassigned to another phone between adb calls.
// Lifecycle commands select one observed ADB transport and never fall back to
// the address. Native RPC ownership is carried by the execution session.
type lifecycleTransport struct {
	provider *Provider
	id       string
	target   string
	identity string
}

func (p *Provider) pinLifecycleTransport(ctx context.Context, d contracts.Device) (*lifecycleTransport, error) {
	return p.pinTransport(ctx, d, "")
}

// Tool inputs belong to the prepared executor's user, even if the foreground
// Android user changes. A current-user read cannot supply a missing binding.
func (p *Provider) preparedAndroidUser(ctx context.Context, d contracts.Device) (string, error) {
	if d.Platform != "android" || d.DeviceID == "" || d.PreparationID == "" || d.SessionID == "" {
		return "", errors.New("ANDROID_PREPARATION_USER_BINDING_REQUIRED")
	}
	agent, err := p.Registry.Get(d)
	if err != nil {
		return "", err
	}
	user := agent.AndroidUserID
	number, err := strconv.ParseUint(user, 10, 32)
	if err != nil || strconv.FormatUint(number, 10) != user {
		return "", errors.New("ANDROID_PREPARATION_USER_BINDING_REQUIRED")
	}
	var status contracts.NativeExecutionStatus
	if err := agent.Call(ctx, "session/status", contracts.NativeSessionRequest{SessionID: d.SessionID}, &status); err != nil {
		return "", err
	}
	if status.SessionID != d.SessionID {
		return "", providers.ErrNativeControlIdentityChanged
	}
	return user, nil
}

func (p *Provider) pinTransport(ctx context.Context, d contracts.Device, _ string) (*lifecycleTransport, error) {
	return p.selectHardwareTransport(ctx, d)
}

func (p *Provider) selectHardwareTransport(ctx context.Context, d contracts.Device) (*lifecycleTransport, error) {
	kind, err := identityKind(d.PlatformIdentityRef)
	if err != nil || d.Platform != "android" || d.Kind != kind || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n") {
		return nil, errors.New("ANDROID_LIFECYCLE_HARDWARE_BINDING_REQUIRED")
	}
	raw, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"devices", "-l"}, Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	id, err := lifecycleTransportID(string(raw), d.DebugTarget)
	if err != nil {
		return nil, err
	}
	return &lifecycleTransport{provider: p, id: id, target: d.DebugTarget, identity: d.PlatformIdentityRef}, nil
}

func (t *lifecycleTransport) run(ctx context.Context, args []string, timeout time.Duration) ([]byte, error) {
	pinned := append([]string{"-t", t.id}, args...)
	return providers.Run(ctx, providers.Command{Tool: t.provider.Tool, Args: pinned, Timeout: timeout})
}
func (t *lifecycleTransport) shell(ctx context.Context, args []string) ([]byte, error) {
	words := make([]string, len(args))
	for i, arg := range args {
		words[i] = shellWord(arg)
	}
	return t.run(ctx, []string{"shell", strings.Join(words, " ")}, 30*time.Second)
}
