package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/webview"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type iosWebViewAdapter struct{ provider *Provider }

var webViewProcessLine = regexp.MustCompile(`^\s*([0-9]+)\s+([A-Za-z]{3}\s+[A-Za-z]{3}\s+[ 0-9][0-9]?\s+[0-9]{2}:[0-9]{2}:[0-9]{2}\s+[0-9]{4})\s+(.+?)\s*$`)

func (p *Provider) WebViewAdapter() webview.Adapter { return &iosWebViewAdapter{provider: p} }

func (a *iosWebViewAdapter) foreground(ctx context.Context, d contracts.Device, app string) error {
	return a.verifyAppContext(ctx, d, app)
}
func (a *iosWebViewAdapter) simulatorOwner(ctx context.Context, d contracts.Device, app string) (webview.WebKitOwner, error) {
	if err := a.foreground(ctx, d, app); err != nil {
		return webview.WebKitOwner{}, err
	}
	raw, err := a.provider.simulator(ctx, d, "get_app_container", app, "app")
	if err != nil {
		return webview.WebKitOwner{}, err
	}
	bundle := strings.TrimSpace(string(raw))
	id, _, err := iosTarget(d)
	if err != nil || !filepath.IsAbs(bundle) || !strings.Contains(bundle, "/Devices/"+id+"/data/Containers/Bundle/Application/") || strings.ContainsAny(bundle, "\x00\r\n") {
		return webview.WebKitOwner{}, errors.New("IOS_WEBVIEW_SIMULATOR_BUNDLE_UNCONFIRMED")
	}
	info, err := a.provider.bundleInfo(ctx, bundle)
	if err != nil || info.ID != app {
		return webview.WebKitOwner{}, errors.New("IOS_WEBVIEW_SIMULATOR_BUNDLE_DIFFERS")
	}
	executable := filepath.Join(bundle, info.Executable)
	raw, err = providers.Run(ctx, providers.Command{Tool: a.provider.processTool, Args: []string{"-axo", "pid=,lstart=,comm="}, Timeout: 3 * time.Second})
	if err != nil {
		return webview.WebKitOwner{}, err
	}
	owner := webview.Owner{}
	count := 0
	for _, line := range strings.Split(string(raw), "\n") {
		match := webViewProcessLine.FindStringSubmatch(line)
		if len(match) == 4 && match[3] == executable {
			count++
			owner = webview.Owner{App: app, ProcessID: match[1], ProcessStart: match[2], Proof: webview.Proof([]any{d.PlatformIdentityRef, match[1], match[2], executable})}
		}
	}
	if count != 1 {
		return webview.WebKitOwner{}, errors.New("IOS_WEBVIEW_SIMULATOR_PROCESS_MISSING_OR_AMBIGUOUS")
	}
	identity, digest, err := simulatorWebKitIdentity(ctx, executable, d.Architectures, info.ID)
	if err != nil {
		return webview.WebKitOwner{}, err
	}
	owner.Proof = webview.Proof([]any{owner, identity, digest})
	if err := a.foreground(ctx, d, app); err != nil {
		return webview.WebKitOwner{}, err
	}
	return webview.WebKitOwner{Native: owner, ApplicationIdentifier: identity}, nil
}

type physicalApp struct {
	ID  string `json:"bundleIdentifier"`
	URL string `json:"url"`
}
type physicalProcess struct {
	PID        int64  `json:"processIdentifier"`
	Executable string `json:"executable"`
}

func physicalWebViewOwner(app string, apps []physicalApp, processes []physicalProcess) (webview.Owner, error) {
	bundle := ""
	for _, entry := range apps {
		if entry.ID == app {
			if bundle != "" {
				return webview.Owner{}, errors.New("IOS_WEBVIEW_APP_BUNDLE_AMBIGUOUS")
			}
			value, err := url.Parse(entry.URL)
			if err != nil || value.Scheme != "file" || value.Host != "" || !filepath.IsAbs(value.Path) {
				return webview.Owner{}, errors.New("IOS_WEBVIEW_APP_BUNDLE_UNCONFIRMED")
			}
			bundle = filepath.Clean(value.Path)
		}
	}
	if bundle == "" {
		return webview.Owner{}, errors.New("IOS_WEBVIEW_APP_NOT_INSTALLED")
	}
	owner := webview.Owner{}
	count := 0
	for _, process := range processes {
		value, err := url.Parse(process.Executable)
		if err != nil || value.Scheme != "file" || value.Host != "" {
			continue
		}
		if strings.HasPrefix(filepath.Clean(value.Path), bundle+string(filepath.Separator)) {
			if process.PID <= 0 {
				return webview.Owner{}, errors.New("IOS_WEBVIEW_PROCESS_PID_INVALID")
			}
			count++
			owner = webview.Owner{App: app, ProcessID: strconv.FormatInt(process.PID, 10), Proof: webview.Proof([]any{app, bundle, process.PID, process.Executable})}
		}
	}
	if count != 1 {
		return webview.Owner{}, errors.New("IOS_WEBVIEW_PROCESS_MISSING_OR_AMBIGUOUS")
	}
	// CoreDevice proves PID and installed executable. The WebKitBrowser adds the
	// actual inspector App-connection generation, and pins Document remote
	// objects. This does not invent a physical-process start timestamp.
	return owner, nil
}
func (a *iosWebViewAdapter) physicalOwner(ctx context.Context, d contracts.Device, app string) (webview.Owner, error) {
	id, simulator, err := iosTarget(d)
	if err != nil || simulator {
		return webview.Owner{}, errors.New("IOS_PHYSICAL_WEBVIEW_TARGET_REQUIRED")
	}
	if _, err := providers.IOSControlEndpoint(ctx, a.provider.Tool, id); err != nil {
		return webview.Owner{}, err
	}
	if err := a.foreground(ctx, d, app); err != nil {
		return webview.Owner{}, err
	}
	appsRead := executiontrace.Stage(ctx, "webkit.owner.app_inventory")
	raw, err := providers.Run(ctx, providers.Command{Tool: a.provider.Tool, Args: []string{"devicectl", "device", "info", "apps", "--device", id, "--json-output", "/dev/stdout"}, Timeout: 5 * time.Second})
	appsRead()
	if err != nil {
		return webview.Owner{}, err
	}
	var apps struct {
		Info struct {
			Outcome string `json:"outcome"`
		} `json:"info"`
		Result struct {
			Apps []physicalApp `json:"apps"`
		} `json:"result"`
	}
	if contracts.DecodeJSON(raw, &apps) != nil || apps.Info.Outcome != "success" || apps.Result.Apps == nil {
		return webview.Owner{}, errors.New("IOS_WEBVIEW_APP_INVENTORY_UNCONFIRMED")
	}
	processesRead := executiontrace.Stage(ctx, "webkit.owner.process_inventory")
	raw, err = providers.Run(ctx, providers.Command{Tool: a.provider.Tool, Args: []string{"devicectl", "device", "info", "processes", "--device", id, "--json-output", "/dev/stdout"}, Timeout: 5 * time.Second})
	processesRead()
	if err != nil {
		return webview.Owner{}, err
	}
	var processes struct {
		Info struct {
			Outcome string `json:"outcome"`
		} `json:"info"`
		Result struct {
			Processes []physicalProcess `json:"runningProcesses"`
		} `json:"result"`
	}
	if contracts.DecodeJSON(raw, &processes) != nil || processes.Info.Outcome != "success" || processes.Result.Processes == nil {
		return webview.Owner{}, errors.New("IOS_WEBVIEW_PROCESS_INVENTORY_UNCONFIRMED")
	}
	owner, err := physicalWebViewOwner(app, apps.Result.Apps, processes.Result.Processes)
	if err != nil {
		return webview.Owner{}, err
	}
	if err := a.foreground(ctx, d, app); err != nil {
		return webview.Owner{}, err
	}
	return owner, nil
}

// Physical WebInspector uses the already paired Apple device service. CoreDevice
// execution tunnels do not guarantee an RSD listener at a fixed TCP port.
func (a *iosWebViewAdapter) physicalConnection(ctx context.Context, d contracts.Device) (io.ReadWriteCloser, error) {
	id, simulator, err := iosTarget(d)
	if err != nil || simulator {
		return nil, errors.New("IOS_PHYSICAL_WEBVIEW_TARGET_REQUIRED")
	}
	return openPairedInspector(ctx, id)
}

func (a *iosWebViewAdapter) Open(ctx context.Context, d contracts.Device, app string, _ webview.Options, resources webview.Resources) (webview.Browser, error) {
	if !webview.ValidApp(app) || resources == nil {
		return nil, errors.New("IOS_WEBVIEW_EXPLICIT_APP_REQUIRED")
	}
	_, simulator, err := iosTarget(d)
	if err != nil {
		return nil, err
	}
	// Bind the installed executable/PID once per inspector lifetime. The wire
	// independently tracks the exact PID, bundle and connection generation;
	// a restarted App invalidates this browser and an explicit fresh bind opens
	// another. Re-enumerating every installed App/process between DOM capture
	// and input can expire an otherwise current capture on a physical device.
	var pinned webview.WebKitOwner
	if simulator {
		pinned, err = a.simulatorOwner(ctx, d, app)
	} else {
		pinned.Native, err = a.physicalOwner(ctx, d, app)
		pinned.ApplicationIdentifier = app
	}
	if err != nil {
		return nil, err
	}
	verify := func(callCtx context.Context) (webview.WebKitOwner, error) {
		if err := a.foreground(callCtx, d, app); err != nil {
			return webview.WebKitOwner{}, err
		}
		return pinned, nil
	}
	dial := func(callCtx context.Context) (io.ReadWriteCloser, error) {
		if !simulator {
			return a.physicalConnection(callCtx, d)
		}
		raw, err := a.provider.simulator(callCtx, d, "spawn", "launchctl", "getenv", "RWI_LISTEN_SOCKET")
		if err != nil {
			return nil, err
		}
		socket := strings.TrimSpace(string(raw))
		if !filepath.IsAbs(socket) || strings.ContainsAny(socket, "\x00\r\n") {
			return nil, errors.New("IOS_SIMULATOR_INSPECTOR_SOCKET_UNAVAILABLE")
		}
		info, err := os.Lstat(socket)
		if err != nil || info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("IOS_SIMULATOR_INSPECTOR_SOCKET_UNAVAILABLE")
		}
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(callCtx, "unix", socket)
	}
	return webview.NewWebKitBrowser(ctx, app, dial, verify, resources)
}
