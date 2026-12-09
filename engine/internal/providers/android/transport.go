package android

import (
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"errors"
	"strconv"
	"strings"
	"time"
)

// A network address can be reassigned to another phone between adb calls.
// Lifecycle commands select one observed ADB transport and never fall back to
// the address. Native RPC ownership is carried by the execution session.
//
// The transport id is an ADB server session handle, not device identity: a
// USB reconnect or wireless renegotiation replaces it while the target stays
// stable. The transport therefore never carries an id forward; every use
// resolves the target's current handle against the live inventory first.
type lifecycleTransport struct {
	provider *Provider
	target   string
	identity string
}

func (p *Provider) pinLifecycleTransport(ctx context.Context, d contracts.Device) (*lifecycleTransport, error) {
	return p.pinTransport(ctx, d)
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
	return user, nil
}

func (p *Provider) pinTransport(ctx context.Context, d contracts.Device) (*lifecycleTransport, error) {
	return p.selectHardwareTransport(ctx, d)
}

func (p *Provider) selectHardwareTransport(ctx context.Context, d contracts.Device) (*lifecycleTransport, error) {
	kind, err := identityKind(d.PlatformIdentityRef)
	if err != nil || d.Platform != "android" || d.Kind != kind || d.DebugTarget == "" || strings.ContainsAny(d.DebugTarget, " \t\r\n") {
		return nil, errors.New("ANDROID_LIFECYCLE_HARDWARE_BINDING_REQUIRED")
	}
	transport := &lifecycleTransport{provider: p, target: d.DebugTarget, identity: d.PlatformIdentityRef}
	if _, err := transport.currentID(ctx); err != nil {
		return nil, err
	}
	return transport, nil
}

// currentID resolves the pinned target against the live inventory. Selection
// stays exact-match on the target observed at attachment; a lost, offline or
// unauthorized carrier is a distinct error, never a silent reselection.
func (t *lifecycleTransport) currentID(ctx context.Context) (string, error) {
	raw, err := providers.Run(ctx, providers.Command{Tool: t.provider.Tool, Args: []string{"devices", "-l"}, Timeout: 5 * time.Second})
	if err != nil {
		return "", err
	}
	return currentTransportID(string(raw), t.target)
}

func (t *lifecycleTransport) run(ctx context.Context, args []string, timeout time.Duration) ([]byte, error) {
	id, err := t.currentID(ctx)
	if err != nil {
		return nil, err
	}
	pinned := append([]string{"-t", id}, args...)
	return providers.Run(ctx, providers.Command{Tool: t.provider.Tool, Args: pinned, Timeout: timeout})
}
func (t *lifecycleTransport) shell(ctx context.Context, args []string) ([]byte, error) {
	words := make([]string, len(args))
	for i, arg := range args {
		words[i] = shellWord(arg)
	}
	return t.run(ctx, []string{"shell", strings.Join(words, " ")}, 30*time.Second)
}
