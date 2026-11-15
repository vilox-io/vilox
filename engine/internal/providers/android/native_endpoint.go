package android

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

var nativeDiagnostic = regexp.MustCompile(`^Row: 0 phase=([a-z_]+), preparationId=([A-Za-z0-9_-]+), errorClass=([A-Za-z0-9_]*), pid=([1-9][0-9]*), listenPort=([0-9]+)$`)

// Android assigns and retains the listener before publishing its port. Reading
// that exact preparation avoids both OEM port collisions and probe/rebind races.
func (p *Provider) waitNativeEndpoint(ctx context.Context, r contracts.PreparationRecord, transport *lifecycleTransport) (nativeProcessIdentity, error) {
	exited := p.Registry.Processes.ExitSignal(providers.ProcessKey(r))
	for {
		select {
		case <-exited:
			return nativeProcessIdentity{}, errors.New("NATIVE_LAUNCHER_EXITED_BEFORE_HELLO")
		case <-ctx.Done():
			return nativeProcessIdentity{}, ctx.Err()
		default:
		}
		raw, err := transport.shell(ctx, []string{"content", "query", "--user", providers.BindingString(r, "androidUserId"), "--uri", "content://dev.vilox.mobile.bootstrap/diagnostics"})
		if err != nil {
			return nativeProcessIdentity{}, err
		}
		fields := nativeDiagnostic.FindStringSubmatch(strings.TrimSpace(string(raw)))
		if fields != nil && fields[2] == r.PreparationID {
			if fields[3] != "" {
				return nativeProcessIdentity{}, errors.New("ANDROID_NATIVE_STARTUP_FAILED:" + fields[1] + ":" + fields[3])
			}
			if fields[1] == "listening" {
				port, err := strconv.ParseUint(fields[5], 10, 16)
				if err != nil || port == 0 {
					return nativeProcessIdentity{}, errors.New("ANDROID_NATIVE_LISTENER_PORT_INVALID")
				}
				return p.nativeProcessIdentity(ctx, r, transport, fields[4], "http://127.0.0.1:"+strconv.FormatUint(port, 10))
			}
		}
		select {
		case <-ctx.Done():
			return nativeProcessIdentity{}, ctx.Err()
		case <-exited:
			return nativeProcessIdentity{}, errors.New("NATIVE_LAUNCHER_EXITED_BEFORE_HELLO")
		case <-time.After(200 * time.Millisecond):
		}
	}
}
