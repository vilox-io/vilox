package android

import (
	"bytes"
	"context"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/executiontrace"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/webview"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type androidWebViewAdapter struct{ provider *Provider }

func (p *Provider) WebViewAdapter() webview.Adapter { return &androidWebViewAdapter{provider: p} }

func (a *androidWebViewAdapter) process(ctx context.Context, d contracts.Device, t *webViewTransport, app string, socket webview.UnixSocket) error {
	defer executiontrace.Stage(ctx, "webview.owner.bind")()
	foreground, err := a.provider.AppContext(ctx, d)
	if err != nil {
		return err
	}
	if foreground != app {
		return errors.New("Android WebView target App is not foreground")
	}
	// Identity and process facts are read on one selected stream.
	commands := [][]string{
		{"ps", "-A", "-o", "PID,UID,NAME"},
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
	raw, err := t.read(ctx, script.String())
	read()
	if err != nil {
		var exit *adbShellExitError
		if errors.As(err, &exit) && exit.status == 1 &&
			strings.TrimSpace(exit.stderr) == "run-as: package not debuggable: "+app {
			return &providers.CodedCause{Code: "ANDROID_WEBVIEW_DEBUGGABLE_APP_REQUIRED", Cause: err}
		}
		return err
	}
	facts := bytes.Split(raw, []byte{0})
	if len(facts) != len(commands) {
		return errors.New("ANDROID_WEBVIEW_PROCESS_SNAPSHOT_INVALID")
	}
	processes, err := webview.ProcessTable(facts[0], app)
	if err != nil {
		return err
	}
	found := false
	for _, p := range processes {
		if p.PID == socket.PID {
			found = true
		}
	}
	if !found {
		return errors.New("ANDROID_WEBVIEW_PROCESS_NOT_OWNED")
	}
	sockets, err := webview.AndroidSockets(facts[1], processes)
	if err != nil {
		return err
	}
	found = false
	for _, current := range sockets {
		if current == socket {
			found = true
		}
	}
	if !found {
		return errors.New("Android WebView socket does not match the current process inventory")
	}
	// A PID in the socket name is only a hint. The exact App UID must be able
	// to prove that the inode is owned by the captured App process.
	if !webview.OwnsSocket(facts[2], socket.Inode) {
		return errors.New("Android WebView socket is not owned by the target App")
	}
	return nil
}

// The browser belongs to the App process bound before the forward was created.
// Each read re-checks that the App is still foreground.
func (a *androidWebViewAdapter) verifyProcess(ctx context.Context, d contracts.Device, app string) error {
	foreground, err := a.provider.AppContext(ctx, d)
	if err != nil {
		return err
	}
	if foreground != app {
		return errors.New("Android WebView target App is not foreground")
	}
	return nil
}

func (a *androidWebViewAdapter) closeForward(ctx context.Context, t *lifecycleTransport, local string) error {
	if _, err := t.run(ctx, []string{"forward", "--remove", local}, 3*time.Second); err != nil {
		return err
	}
	return nil
}

func (a *androidWebViewAdapter) Open(ctx context.Context, d contracts.Device, app string, _ webview.Options) (result webview.Browser, resultErr error) {
	if !webview.ValidApp(app) {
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
		if err := a.process(ctx, d, t, app, socket); err != nil {
			return nil, err
		}
		port, err := providers.FreePort()
		if err != nil {
			return nil, err
		}
		local, remote := "tcp:"+strconv.Itoa(port), "localabstract:"+socket.Name
		closeRoute := func(closeCtx context.Context) error {
			return a.closeForward(closeCtx, t.lifecycleTransport, local)
		}
		if _, err := t.run(ctx, []string{"forward", "--no-rebind", local, remote}, 3*time.Second); err != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = closeRoute(closeCtx)
			cancel()
			return nil, err
		}
		browser, err := webview.NewCDPBrowser(fmt.Sprintf("http://127.0.0.1:%d", port), app, func(verifyCtx context.Context) error {
			return a.verifyProcess(verifyCtx, d, app)
		}, closeRoute)
		if err != nil {
			return nil, err
		}
		members = append(members, webview.BrowserMember{Key: socket.Name, Browser: browser})
	}
	return webview.NewBrowserSet(members)
}
