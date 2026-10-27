package android

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/webview"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type androidWebViewAdapter struct{ provider *Provider }

type androidWebViewContextError struct{ cause error }

func (e *androidWebViewContextError) Error() string {
	return "ANDROID_WEBVIEW_CONTEXT_UNCONFIRMED"
}
func (e *androidWebViewContextError) Unwrap() error { return e.cause }

func (p *Provider) WebViewAdapter() webview.Adapter { return &androidWebViewAdapter{provider: p} }

func (a *androidWebViewAdapter) process(ctx context.Context, d contracts.Device, t *lifecycleTransport, app string, socket webview.UnixSocket) (webview.Owner, error) {
	defer executiontrace.Stage(ctx, "webview.owner")()
	if err := t.verify(ctx); err != nil {
		return webview.Owner{}, err
	}
	foreground, err := a.provider.AppContext(ctx, d)
	if err != nil {
		return webview.Owner{}, &androidWebViewContextError{cause: err}
	}
	if foreground != app {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_FOREGROUND_UNCONFIRMED")
	}
	// These read-only process facts belong to one verification. Collect them
	// on the pinned transport in one shell, instead of starting five ADB
	// clients between a DOM snapshot and its input. A failed read aborts the
	// command; NUL frames preserve newlines and cannot occur in these listings.
	commands := [][]string{
		{"ps", "-A", "-o", "PID,UID,NAME"},
		{"cat", "/proc/" + socket.PID + "/stat"},
		{"cat", "/proc/" + socket.PID + "/status"},
		{"cat", "/proc/net/unix"},
		{"run-as", app, "ls", "-l", "/proc/" + socket.PID + "/fd"},
	}
	var script strings.Builder
	script.WriteString("set -e\n")
	for index, command := range commands {
		if index > 0 {
			script.WriteString("printf '\\000'\n")
		}
		for index, word := range command {
			if index > 0 {
				script.WriteByte(' ')
			}
			script.WriteString(shellWord(word))
		}
		script.WriteByte('\n')
	}
	read := executiontrace.Stage(ctx, "webview.owner.process")
	raw, err := t.run(ctx, []string{"shell", script.String()}, 30*time.Second)
	read()
	if err != nil {
		return webview.Owner{}, err
	}
	facts := bytes.Split(raw, []byte{0})
	if len(facts) != len(commands) {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_PROCESS_SNAPSHOT_INVALID")
	}
	processes, err := webview.ProcessTable(facts[0], app)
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
	start, err := webview.ProcessStart(facts[1], socket.PID)
	if err != nil {
		return webview.Owner{}, err
	}
	uid, err := webview.ProcessUID(facts[2])
	if err != nil {
		return webview.Owner{}, err
	}
	sockets, err := webview.AndroidSockets(facts[3], processes)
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
	if !webview.OwnsSocket(facts[4], socket.Inode) {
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

func (a *androidWebViewAdapter) forwardPresent(ctx context.Context, serial, local, remote string) (bool, error) {
	// Forwarding listeners belong to the host ADB server. Its complete inventory
	// remains authoritative after the device transport has been replaced.
	raw, err := providers.Run(ctx, providers.Command{Tool: a.provider.Tool, Args: []string{"forward", "--list"}, Timeout: 3 * time.Second})
	if err != nil {
		return false, err
	}
	return androidForwardPresent(raw, serial, local, remote)
}

func (a *androidWebViewAdapter) ConfirmForwardAbsent(ctx context.Context, metadata map[string]any) (string, error) {
	serial, _ := metadata["debugTarget"].(string)
	local, _ := metadata["local"].(string)
	remote, _ := metadata["remote"].(string)
	if serial == "" || local == "" || remote == "" {
		return "", errors.New("ANDROID_WEBVIEW_FORWARD_BINDING_REQUIRED")
	}
	present, err := a.forwardPresent(ctx, serial, local, remote)
	if err != nil {
		return "", err
	}
	if present {
		return "", errors.New("ANDROID_WEBVIEW_FORWARD_CLOSURE_UNCONFIRMED")
	}
	return "owned-adb-forward-absent:" + serial + ":" + local + ":" + remote, nil
}

func (a *androidWebViewAdapter) closeForward(ctx context.Context, t *lifecycleTransport, metadata map[string]any) (string, error) {
	local, _ := metadata["local"].(string)
	remote, _ := metadata["remote"].(string)
	present, err := a.forwardPresent(ctx, t.target, local, remote)
	if err != nil {
		return "", err
	}
	if present {
		if err := t.verify(ctx); err != nil {
			return "", err
		}
		if _, err := t.run(ctx, []string{"forward", "--remove", local}, 3*time.Second); err != nil {
			return "", err
		}
	}
	return a.ConfirmForwardAbsent(ctx, metadata)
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
	if len(sockets) == 0 {
		return nil, webview.ErrNoTargets
	}
	if len(sockets) > 16 {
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
		metadata := map[string]any{"platform": "android", "debugTarget": t.target, "transportId": t.id, "local": local, "remote": remote, "processProof": before.Proof}
		resource, err := resources.Prepare(ctx, "forward", metadata)
		if err != nil {
			return nil, err
		}
		closeRoute := func(closeCtx context.Context) error {
			proof, err := a.closeForward(closeCtx, t, metadata)
			if err != nil {
				return err
			}
			return resources.Closed(closeCtx, resource, proof)
		}
		if _, err := t.run(ctx, []string{"forward", "--no-rebind", local, remote}, 3*time.Second); err != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = closeRoute(closeCtx)
			cancel()
			return nil, errors.New("ANDROID_WEBVIEW_FORWARD_CREATION_UNCONFIRMED")
		}
		raw, err = t.run(ctx, []string{"forward", "--list"}, 3*time.Second)
		present, verifyErr := androidForwardPresent(raw, t.target, local, remote)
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
