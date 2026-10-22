package main

import (
	"context"
	"dev.vilox/engine/internal/api"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/payload"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/providers/android"
	"dev.vilox/engine/internal/providers/harmony"
	"dev.vilox/engine/internal/providers/ios"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/webui"
	"dev.vilox/engine/internal/webview"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, "viloxd:", e)
		os.Exit(70)
	}
}
func run() (result error) {
	syscall.Umask(0077)
	root := flag.String("state", client.DefaultRoot(), "Vilox Engine state directory")
	socket := flag.String("socket", "", "authenticated local control socket")
	scrcpy := flag.String("scrcpy", "", "pinned scrcpy preview artifact")
	worker := flag.String("worker", "", "matching worker bootstrap")
	payloadManifest := flag.String("payload-manifest", "", "exact packaged runtime manifest")
	webAddress := flag.String("web-listen", "", "local Studio web endpoint (for example 127.0.0.1:5123)")
	webAssets := flag.String("web-assets", "", "built Studio UI directory")
	node := flag.String("node", "node", "Node runtime path")
	flag.Parse()
	if *payloadManifest != "" {
		if e := payload.Verify(*payloadManifest); e != nil {
			return e
		}
	}
	var e error
	*root, e = filepath.Abs(*root)
	if e != nil {
		return e
	}
	if *socket == "" {
		*socket = client.Socket(*root)
	}
	lockRoot := client.DefaultRoot()
	lock, e := store.Singleton(lockRoot)
	if e != nil {
		return e
	}
	defer lock.Close()
	db, e := store.Open(*root)
	if e != nil {
		return e
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	var keys privacy.KeyStore = privacy.Keychain{}
	priv := privacy.New(keys)
	ev, e := evidence.New(db, priv)
	if e != nil {
		return e
	}
	auth := authz.New(db, keys)
	scopes := []string{"view", "control.manual", "run", "network.manual", "evidence.raw", "policy.admin"}
	var desktopToken string
	for _, kind := range []string{"cli", "desktop", "mcp"} {
		given := scopes
		principalKind := kind
		if kind == "mcp" {
			given = []string{"bootstrap.mcp", "view"}
			principalKind = "mcp-bootstrap"
		}
		token, err := auth.Client(context.Background(), client.ClientID(*root, kind), principalKind, given)
		if err != nil {
			return err
		}
		if kind == "desktop" {
			desktopToken = token
		}
	}
	registry := providers.NewRegistry()
	registry.Root = filepath.Join(*root, "preparation")
	registry.Workspace = func(ctx context.Context, id string) (contracts.Workspace, error) {
		var w contracts.Workspace
		_, e := db.Get(ctx, "workspace", id, &w)
		return w, e
	}
	ps := []providers.Provider{android.New(providers.InstalledTool("adb"), registry), ios.New(providers.InstalledTool("xcrun"), registry), harmony.New(providers.InstalledTool("hdc"), registry)}
	a := authority.New(db, ev, priv, ps)
	adapters := map[string]webview.Adapter{}
	for _, provider := range ps {
		if v, ok := provider.(interface{ WebViewAdapter() webview.Adapter }); ok {
			adapters[provider.Platform()] = v.WebViewAdapter()
		}
	}
	web := webview.New(db, ev, adapters)
	a.SetWebViews(web)
	defer func() { result = errors.Join(result, web.Close(context.Background())) }()
	if e = a.Recover(context.Background()); e != nil {
		return e
	}
	if _, e = a.List(context.Background(), false); e != nil {
		return e
	}
	n := netplane.New(db, ev, priv)
	routeAdapters := map[string]proxyroute.Adapter{}
	for _, provider := range ps {
		if adapter, ok := provider.(proxyroute.Adapter); ok {
			routeAdapters[provider.Platform()] = adapter
		}
	}
	n.Routes = proxyroute.New(db, routeAdapters, registry.InstanceID, n.ClaimProxyRoute, n.VerifyProxyListener)
	defer func() { result = errors.Join(result, n.Close()) }()
	if e = n.Recover(context.Background()); e != nil {
		return e
	}
	supervisor := &workersup.Supervisor{Store: db, Node: *node, Bootstrap: *worker, Socket: *socket}
	orch := orchestrator.New(db, a, auth, ev, n, supervisor, priv)
	if e = orch.Recover(context.Background()); e != nil {
		return e
	}
	gateway := model.New(db, priv, ev)
	orch.SetModel(gateway)
	origins := []string{"tauri://localhost", "http://tauri.localhost", "https://tauri.localhost", "http://127.0.0.1:5123"}
	var browser *http.Server
	var browserListener net.Listener
	browserURL := ""
	if (*webAddress == "") != (*webAssets == "") {
		return fmt.Errorf("web-listen and web-assets are required together")
	}
	if *webAddress != "" {
		host, _, err := net.SplitHostPort(*webAddress)
		if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
			return fmt.Errorf("Studio web endpoint must be loopback")
		}
		assets, err := os.OpenRoot(*webAssets)
		if err != nil {
			return err
		}
		defer assets.Close()
		browserListener, err = net.Listen("tcp", *webAddress)
		if err != nil {
			return err
		}
		defer browserListener.Close()
		browserURL = "http://" + browserListener.Addr().String()
		handler, err := webui.Handler(client.New(*socket, desktopToken), browserURL, "/__vilox", assets.FS())
		if err != nil {
			return err
		}
		browser = &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 1 << 16}
		defer browser.Close()
		origins = append(origins, browserURL)
	}
	media, e := authority.NewMedia(a, *scrcpy, origins)
	if e != nil {
		return e
	}
	defer media.Close()
	server := &api.Server{Media: media, Store: db, Auth: auth, Authority: a, Orchestrator: orch, Net: n, Evidence: ev, Privacy: priv, Model: gateway, Socket: *socket}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go a.Monitor(ctx)
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		ticks := 0
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				a.SweepManual(ctx, now)
				ticks++
				if ticks%6 == 0 {
					_ = db.CompactRequests(ctx, now)
					workspaces, err := db.List(ctx, "workspace", "")
					if err == nil {
						for _, raw := range workspaces {
							var workspace contracts.Workspace
							if json.Unmarshal(raw, &workspace) == nil {
								if err = ev.Collect(ctx, workspace.WorkspaceID, now); err != nil {
									_ = db.Append(ctx, workspace.WorkspaceID, "evidence.retention_requires_attention", workspace.WorkspaceID, map[string]any{"reason": "retention or quota maintenance unavailable"})
								}
								if err = n.CollectReviews(ctx, workspace.WorkspaceID, now); err != nil {
									_ = db.Append(ctx, workspace.WorkspaceID, "network.review_retention_requires_attention", workspace.WorkspaceID, map[string]any{"reason": "draft review maintenance unavailable"})
								}
							}
						}
					}
				}
			}
		}
	}()
	return server.Serve(ctx, func() error {
		if browser != nil {
			go func() {
				if err := browser.Serve(browserListener); err != nil && err != http.ErrServerClosed {
					fmt.Fprintln(os.Stderr, "Studio web server stopped:", err)
					cancel()
				}
			}()
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"status": "ready", "socket": *socket, "webURL": browserURL, "protocolVersion": contracts.ProtocolVersion})
	})
}
