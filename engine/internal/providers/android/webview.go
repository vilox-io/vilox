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

func (a *androidWebViewAdapter) process(ctx context.Context, d contracts.Device, t *webViewTransport, app string, socket webview.UnixSocket) (webview.Owner, error) {
	defer executiontrace.Stage(ctx, "webview.owner.bind")()
	foreground, err := a.provider.AppContext(ctx, d)
	if err != nil {
		return webview.Owner{}, &androidWebViewContextError{cause: err}
	}
	if foreground != app {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_FOREGROUND_UNCONFIRMED")
	}
	// Identity and process facts are read on one selected stream. The runtime
	// checks replace repeated host subprocesses and AVD-console discovery in
	// this hot path; they never substitute for process/socket ownership.
	commands := [][]string{
		{"cat", "/proc/sys/kernel/random/boot_id"},
		{"ps", "-A", "-o", "PID,UID,NAME"},
		{"cat", "/proc/" + socket.PID + "/stat"},
		{"cat", "/proc/" + socket.PID + "/status"},
		{"cat", "/proc/net/unix"},
		{"run-as", app, "ls", "-l", "/proc/" + socket.PID + "/fd"},
		{"cat", "/proc/sys/kernel/random/boot_id"},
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
	raw, err := t.read(ctx, script.String())
	read()
	if err != nil {
		var exit *adbShellExitError
		if errors.As(err, &exit) && exit.status == 1 &&
			strings.TrimSpace(exit.stderr) == "run-as: package not debuggable: "+app {
			return webview.Owner{}, &providers.CodedCause{Code: "ANDROID_WEBVIEW_DEBUGGABLE_APP_REQUIRED", Cause: err}
		}
		return webview.Owner{}, err
	}
	facts := bytes.Split(raw, []byte{0})
	if len(facts) != len(commands) {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_PROCESS_SNAPSHOT_INVALID")
	}
	if strings.TrimSpace(string(facts[0])) != t.runtimeBoot || strings.TrimSpace(string(facts[len(facts)-1])) != t.runtimeBoot {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_RUNTIME_CHANGED")
	}
	facts = facts[1 : len(facts)-1]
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
	return webview.Owner{App: app, ProcessID: socket.PID, ProcessStart: start, Proof: webview.Proof(map[string]any{"uid": uid, "processes": processes, "socket": socket, "start": start, "hardware": d.PlatformIdentityRef, "boot": t.runtimeBoot})}, nil
}

// App UID and FD ownership are established when this browser is opened. Their
// proof belongs to that exact process and listener, not to an observation's age.
// Verify the live process incarnation and listening inode around each protocol
// read; a restarted process or replaced socket needs a new full binding.
func (a *androidWebViewAdapter) verifyProcess(ctx context.Context, d contracts.Device, t *webViewTransport, app string, socket webview.UnixSocket, owner webview.Owner) (webview.Owner, error) {
	defer executiontrace.Stage(ctx, "webview.owner")()
	foreground, err := a.provider.AppContext(ctx, d)
	if err != nil {
		return webview.Owner{}, &androidWebViewContextError{cause: err}
	}
	if foreground != app {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_FOREGROUND_UNCONFIRMED")
	}
	read := executiontrace.Stage(ctx, "webview.owner.process")
	raw, err := t.read(ctx, "set -e\ncat /proc/sys/kernel/random/boot_id\nprintf '\\000'\ncat "+shellWord("/proc/"+socket.PID+"/stat")+"\nprintf '\\000'\ncat /proc/net/unix\nprintf '\\000'\ncat /proc/sys/kernel/random/boot_id")
	read()
	if err != nil {
		return webview.Owner{}, err
	}
	facts := bytes.Split(raw, []byte{0})
	if len(facts) != 4 {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_PROCESS_SNAPSHOT_INVALID")
	}
	if strings.TrimSpace(string(facts[0])) != t.runtimeBoot || strings.TrimSpace(string(facts[3])) != t.runtimeBoot {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_RUNTIME_CHANGED")
	}
	start, err := webview.ProcessStart(facts[1], socket.PID)
	if err != nil || start != owner.ProcessStart {
		return webview.Owner{}, errors.New("ANDROID_WEBVIEW_APP_RESTARTED")
	}
	sockets, err := webview.AndroidSockets(facts[2], []webview.LinuxProcess{{PID: socket.PID}})
	if err != nil {
		return webview.Owner{}, err
	}
	for _, current := range sockets {
		if current == socket {
			return owner, nil
		}
	}
	return webview.Owner{}, errors.New("ANDROID_WEBVIEW_SOCKET_CHANGED")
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
	t, err := a.provider.pinWebViewTransport(ctx, d)
	if err != nil {
		return nil, err
	}
	raw, err := t.read(ctx, "ps -A -o PID,UID,NAME")
	if err != nil {
		return nil, err
	}
	processes, err := webview.ProcessTable(raw, app)
	if err != nil {
		return nil, err
	}
	raw, err = t.read(ctx, "cat /proc/net/unix")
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
			proof, err := a.closeForward(closeCtx, t.lifecycleTransport, metadata)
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
			return a.verifyProcess(verifyCtx, d, t, app, socket, before)
		}, closeRoute)
		if err != nil {
			return nil, err
		}
		members = append(members, webview.BrowserMember{Key: socket.Name, Browser: browser})
	}
	return webview.NewBrowserSet(members)
}
