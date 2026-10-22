package android

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/webview"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type androidWebViewAdapter struct{ provider *Provider }

type androidWebViewObservationError struct{ cause error }

func (e *androidWebViewObservationError) Error() string {
	return "ANDROID_WEBVIEW_OBSERVATION_UNCONFIRMED"
}
func (e *androidWebViewObservationError) Unwrap() error { return e.cause }

func (p *Provider) WebViewAdapter() webview.Adapter { return &androidWebViewAdapter{provider: p} }

func (a *androidWebViewAdapter) process(ctx context.Context, d contracts.Device, t *lifecycleTransport, app string, socket webview.UnixSocket) (webview.Owner, error) {
	if err := t.verify(ctx); err != nil {
		return webview.Owner{}, err
	}
	observation, err := a.provider.PlatformProvider.Observe(ctx, d)
	if err != nil {
		return webview.Owner{}, &androidWebViewObservationError{cause: err}
	}
	if observation.AppContext != app || observation.Epoch != d.Epoch || observation.ProviderInstance != d.ProviderInstance {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_FOREGROUND_UNCONFIRMED")
	}
	raw, err := t.shell(ctx, []string{"ps", "-A", "-o", "PID,UID,NAME"})
	if err != nil {
		return webview.Owner{}, err
	}
	processes, err := webview.ProcessTable(raw, app)
	if err != nil {
		return webview.Owner{}, err
	}
	found := false
	for _, p := range processes {
		if p.PID == socket.PID {
			found = true
		}
	}
	if !found {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_PROCESS_NOT_OWNED")
	}
	raw, err = t.shell(ctx, []string{"cat", "/proc/" + socket.PID + "/stat"})
	if err != nil {
		return webview.Owner{}, err
	}
	start, err := webview.ProcessStart(raw, socket.PID)
	if err != nil {
		return webview.Owner{}, err
	}
	raw, err = t.shell(ctx, []string{"cat", "/proc/" + socket.PID + "/status"})
	if err != nil {
		return webview.Owner{}, err
	}
	uid, err := webview.ProcessUID(raw)
	if err != nil {
		return webview.Owner{}, err
	}
	raw, err = t.shell(ctx, []string{"cat", "/proc/net/unix"})
	if err != nil {
		return webview.Owner{}, err
	}
	sockets, err := webview.AndroidSockets(raw, processes)
	if err != nil {
		return webview.Owner{}, err
	}
	found = false
	for _, current := range sockets {
		if current == socket {
			found = true
		}
	}
	if !found {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_SOCKET_CHANGED")
	}
	// A PID in the socket name is only a hint. The exact App UID must be able
	// to prove that the inode is owned by the captured App process.
	raw, err = t.shell(ctx, []string{"run-as", app, "ls", "-l", "/proc/" + socket.PID + "/fd"})
	if err != nil || !webview.OwnsSocket(raw, socket.Inode) {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_SOCKET_OWNER_UNCONFIRMED")
	}
	if err := t.verify(ctx); err != nil {
		return webview.Owner{}, err
	}
	return webview.Owner{App: app, ProcessID: socket.PID, ProcessStart: start, Proof: webview.Proof(map[string]any{"uid": uid, "processes": processes, "socket": socket, "start": start, "hardware": d.PlatformIdentityRef, "boot": d.BootIdentity})}, nil
}

func androidForwardPresent(raw []byte, serial, local, remote string) (bool, error) {
	found := false
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return false, errors.New("ANDROID_WEBVIEW_FORWARD_INVENTORY_INVALID")
		}
		if fields[1] == local {
			if found || fields[0] != serial || fields[2] != remote {
				return false, errors.New("ANDROID_WEBVIEW_FORWARD_OWNER_CHANGED")
			}
			found = true
		}
	}
	return found, nil
}

func (a *androidWebViewAdapter) Open(ctx context.Context, d contracts.Device, app string, _ webview.Options, resources webview.Resources) (result webview.Browser, resultErr error) {
	if !webview.ValidApp(app) || resources == nil {
		return nil, errors.New("ANDROID_WEBVIEW_EXPLICIT_APP_REQUIRED")
	}
	t, err := a.provider.pinLifecycleTransport(ctx, d)
	if err != nil {
		return nil, err
	}
	raw, err := t.shell(ctx, []string{"ps", "-A", "-o", "PID,UID,NAME"})
	if err != nil {
		return nil, err
	}
	processes, err := webview.ProcessTable(raw, app)
	if err != nil {
		return nil, err
	}
	raw, err = t.shell(ctx, []string{"cat", "/proc/net/unix"})
	if err != nil {
		return nil, err
	}
	sockets, err := webview.AndroidSockets(raw, processes)
	if err != nil {
		return nil, err
	}
	if len(sockets) == 0 || len(sockets) > 16 {
		return nil, errors.New("ANDROID_APP_HAS_NO_OWNED_DEBUGGABLE_WEBVIEW")
	}
	members := []webview.BrowserMember{}
	defer func() {
		if resultErr != nil {
			for _, member := range members {
				_ = member.Browser.Close()
			}
		}
	}()
	for _, socket := range sockets {
		socket := socket
		before, err := a.process(ctx, d, t, app, socket)
		if err != nil {
			return nil, err
		}
		port, err := providers.FreePort()
		if err != nil {
			return nil, err
		}
		local, remote := "tcp:"+strconv.Itoa(port), "localabstract:"+socket.Name
		resource, err := resources.Prepare(ctx, "forward", map[string]any{"platform": "android", "debugTarget": d.DebugTarget, "transportId": t.id, "local": local, "remote": remote, "processProof": before.Proof})
		if err != nil {
			return nil, err
		}
		closeRoute := func(closeCtx context.Context) error {
			if err := t.verify(closeCtx); err != nil {
				return err
			}
			raw, err := t.run(closeCtx, []string{"forward", "--list"}, 3*time.Second)
			if err != nil {
				return err
			}
			present, err := androidForwardPresent(raw, d.DebugTarget, local, remote)
			if err != nil {
				return err
			}
			if present {
				if _, err := t.run(closeCtx, []string{"forward", "--remove", local}, 3*time.Second); err != nil {
					return err
				}
			}
			raw, err = t.run(closeCtx, []string{"forward", "--list"}, 3*time.Second)
			if err != nil {
				return err
			}
			present, err = androidForwardPresent(raw, d.DebugTarget, local, remote)
			if err != nil || present {
				return errors.New("ANDROID_WEBVIEW_FORWARD_CLOSURE_UNCONFIRMED")
			}
			return resources.Closed(closeCtx, resource, "owned-adb-forward-absent:"+d.DebugTarget+":"+local+":"+remote)
		}
		if _, err := t.run(ctx, []string{"forward", "--no-rebind", local, remote}, 3*time.Second); err != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = closeRoute(closeCtx)
			cancel()
			return nil, errors.New("ANDROID_WEBVIEW_FORWARD_CREATION_UNCONFIRMED")
		}
		raw, err = t.run(ctx, []string{"forward", "--list"}, 3*time.Second)
		present, verifyErr := androidForwardPresent(raw, d.DebugTarget, local, remote)
		if err != nil || verifyErr != nil || !present {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = closeRoute(closeCtx)
			cancel()
			return nil, errors.New("ANDROID_WEBVIEW_FORWARD_CREATION_UNCONFIRMED")
		}
		browser, err := webview.NewCDPBrowser(fmt.Sprintf("http://127.0.0.1:%d", port), app, func(verifyCtx context.Context) (webview.Owner, error) {
			owner, err := a.process(verifyCtx, d, t, app, socket)
			if err == nil && owner != before {
				return webview.Owner{}, errors.New("ANDROID_WEBVIEW_APP_RESTARTED")
			}
			return owner, err
		}, closeRoute)
		if err != nil {
			return nil, err
		}
		members = append(members, webview.BrowserMember{Key: socket.Name, Browser: browser})
	}
	return webview.NewBrowserSet(members)
}
