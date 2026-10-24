package ios

import (
	"context"
	"dev.vilox/engine/internal/contracts"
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

	goios "github.com/danielpaulus/go-ios/ios"
	ioshttp "github.com/danielpaulus/go-ios/ios/http"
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
	identity, digest, err := simulatorWebKitIdentity(ctx, executable, d.Architectures)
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
	raw, err := providers.Run(ctx, providers.Command{Tool: a.provider.Tool, Args: []string{"devicectl", "device", "info", "apps", "--device", id, "--json-output", "/dev/stdout"}, Timeout: 5 * time.Second})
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
	raw, err = providers.Run(ctx, providers.Command{Tool: a.provider.Tool, Args: []string{"devicectl", "device", "info", "processes", "--device", id, "--json-output", "/dev/stdout"}, Timeout: 5 * time.Second})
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

func inspectorServicePort(handshake map[string]any, udid string) (int, error) {
	properties, ok := handshake["Properties"].(map[string]any)
	if !ok || properties["UniqueDeviceID"] != udid || handshake["MessageType"] != "Handshake" {
		return 0, errors.New("IOS_WEBINSPECTOR_RSD_HARDWARE_DIFFERS")
	}
	services, ok := handshake["Services"].(map[string]any)
	if !ok {
		return 0, errors.New("IOS_WEBINSPECTOR_RSD_SERVICES_UNCONFIRMED")
	}
	service, ok := services["com.apple.webinspector.shim.remote"].(map[string]any)
	if !ok {
		return 0, errors.New("IOS_WEBINSPECTOR_RSD_SERVICE_UNAVAILABLE")
	}
	raw, ok := service["Port"].(string)
	if !ok {
		return 0, errors.New("IOS_WEBINSPECTOR_RSD_PORT_INVALID")
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return 0, errors.New("IOS_WEBINSPECTOR_RSD_PORT_INVALID")
	}
	return port, nil
}

// Existing CoreDevice tunnel and service availability are prerequisites. This
// function never pairs a device, mounts an image, or starts a tunnel service.
func (a *iosWebViewAdapter) physicalConnection(ctx context.Context, d contracts.Device) (io.ReadWriteCloser, error) {
	id, simulator, err := iosTarget(d)
	if err != nil || simulator {
		return nil, errors.New("IOS_PHYSICAL_WEBVIEW_TARGET_REQUIRED")
	}
	endpoint, err := providers.IOSControlEndpoint(ctx, a.provider.Tool, id)
	if err != nil {
		return nil, err
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	address := parsed.Hostname()
	deadline := time.Now().Add(8 * time.Second)
	if value, ok := ctx.Deadline(); ok && value.Before(deadline) {
		deadline = value
	}
	dialer := net.Dialer{Deadline: deadline}
	rsd, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(address, "58783"))
	if err != nil {
		return nil, errors.New("IOS_WEBINSPECTOR_RSD_UNAVAILABLE")
	}
	_ = rsd.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = rsd.Close() })
	defer stop()
	defer rsd.Close()
	tcp, ok := rsd.(*net.TCPConn)
	if !ok {
		return nil, errors.New("IOS_WEBINSPECTOR_RSD_TRANSPORT_INVALID")
	}
	httpConnection, err := ioshttp.NewHttpConnection(tcp)
	if err != nil {
		return nil, errors.New("IOS_WEBINSPECTOR_RSD_HANDSHAKE_FAILED")
	}
	xpc, err := goios.CreateXpcConnection(httpConnection)
	if err != nil {
		return nil, errors.New("IOS_WEBINSPECTOR_RSD_HANDSHAKE_FAILED")
	}
	handshake, err := xpc.ReceiveOnClientServerStream()
	if err != nil {
		return nil, errors.New("IOS_WEBINSPECTOR_RSD_HANDSHAKE_FAILED")
	}
	port, err := inspectorServicePort(handshake, id)
	if err != nil {
		return nil, err
	}
	connection, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(address, strconv.Itoa(port)))
	if err != nil {
		return nil, errors.New("IOS_WEBINSPECTOR_SHIM_UNAVAILABLE")
	}
	_ = connection.SetDeadline(deadline)
	if err := goios.RsdCheckin(connection); err != nil {
		connection.Close()
		return nil, errors.New("IOS_WEBINSPECTOR_SHIM_CHECKIN_FAILED")
	}
	_ = connection.SetDeadline(time.Time{})
	current, err := providers.IOSControlEndpoint(ctx, a.provider.Tool, id)
	if err != nil || current != endpoint {
		connection.Close()
		return nil, errors.New("IOS_WEBINSPECTOR_COREDEVICE_ROUTE_CHANGED")
	}
	return connection, nil
}

func (a *iosWebViewAdapter) Open(ctx context.Context, d contracts.Device, app string, _ webview.Options, resources webview.Resources) (webview.Browser, error) {
	if !webview.ValidApp(app) || resources == nil {
		return nil, errors.New("IOS_WEBVIEW_EXPLICIT_APP_REQUIRED")
	}
	_, simulator, err := iosTarget(d)
	if err != nil {
		return nil, err
	}
	verify := func(callCtx context.Context) (webview.WebKitOwner, error) {
		if simulator {
			return a.simulatorOwner(callCtx, d, app)
		}
		owner, err := a.physicalOwner(callCtx, d, app)
		return webview.WebKitOwner{Native: owner, ApplicationIdentifier: app}, err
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
