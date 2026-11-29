package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"dev.vilox/engine/internal/api"
	"dev.vilox/engine/internal/appsdk"
	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/flowdecode"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/payload"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/providers/android"
	"dev.vilox/engine/internal/providers/harmony"
	"dev.vilox/engine/internal/providers/ios"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/runtimecontrol"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/webview"
	"dev.vilox/engine/internal/workersup"
)

func runEngine(ctx context.Context, cancel context.CancelFunc, c config) (result error) {
	startup := newStartupMetrics(slog.Default(), time.Now)
	defer func() { startup.finish(result) }()
	if err := c.paths.Prepare(c.root); err != nil {
		return err
	}
	lock, e := c.paths.Lock(ctx, "engine", false)
	if e != nil {
		return e
	}
	defer lock.Close()
	var lifecycle *runtimecontrol.Lifecycle
	defer func() {
		if lifecycle != nil {
			result = errors.Join(result, lifecycle.Stopped(result))
		}
	}()
	openFinished := startup.begin("store.open")
	db, e := store.Open(c.root)
	openFinished(e)
	if e != nil {
		return e
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	ev, e := evidence.New(db)
	if e != nil {
		return e
	}
	auth := authz.New(db)
	if _, e = auth.Operator(ctx); e != nil {
		return e
	}
	var storeIdentity struct {
		ID string `json:"id"`
	}
	if _, e = db.Get(ctx, "store_identity", "active", &storeIdentity); errors.Is(e, store.ErrNotFound) {
		storeIdentity.ID = store.ID("store")
		e = db.Put(ctx, "store_identity", "active", "", storeIdentity)
	}
	if e != nil {
		return e
	}
	registry := providers.NewRegistry()
	registry.Root = filepath.Join(c.root, "preparation")
	registry.Workspace = func(ctx context.Context, id string) (contracts.Workspace, error) {
		var w contracts.Workspace
		_, e := db.Get(ctx, "workspace", id, &w)
		return w, e
	}
	providersFinished := startup.begin("providers.assemble")
	iosProvider := ios.New(providers.InstalledTool("xcrun"), registry)
	iosProvider.WebInspectorHelper = c.iosWebInspectorHelper
	harmonyTool, harmonyToolErr := providers.InstalledToolE("hdc")
	if harmonyToolErr != nil {
		providersFinished(harmonyToolErr)
		return harmonyToolErr
	}
	harmonyProvider := harmony.New(harmonyTool, registry)
	harmonyProvider.CertificateCAHash = func(context.Context) (string, error) {
		ca, err := netplane.EnsureHostCA(db)
		if err != nil {
			return "", err
		}
		return digest.Hash(ca.Cert.Raw), nil
	}
	ps := []providers.Provider{android.New(providers.InstalledTool("adb"), registry), iosProvider, harmonyProvider}
	providersFinished(nil)
	a := authority.New(db, ev, ps)
	iosProvider.AgentControlCall = a.IOSAgentControlCall
	if c.payloadManifest != "" {
		iosProvider.AgentControlDelivery = filepath.Join(filepath.Dir(c.payloadManifest), "native", "ios-agent", "physical", "vilox-ios-agent-delivery.json")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	// Owned source processes retain their immutable payload executable even
	// when a later Engine upgrade replaces the stable main executable.
	if c.payloadManifest != "" {
		executable = filepath.Join(filepath.Dir(c.payloadManifest), "bin/vilox-engine")
	}
	a.AppSources = appsource.New(filepath.Join(c.root, "app-sources"), executable)
	adapters := map[string]webview.Adapter{}
	for _, provider := range ps {
		if v, ok := provider.(interface{ WebViewAdapter() webview.Adapter }); ok {
			adapters[provider.Platform()] = v.WebViewAdapter()
		}
	}
	web := webview.New(db, ev, adapters)
	a.SetWebViews(web)
	defer func() { result = errors.Join(result, web.Close(context.Background())) }()
	if e = startup.run(ctx, "authority.recover", a.Recover); e != nil {
		return e
	}
	n := netplane.New(db, ev)
	a.PreparationSources = n
	n.ConfirmCaptureControl = a.ConfirmPinnedControl
	n.ConfirmPendingCaptureHandoff = a.ConfirmPendingNativeSessionHandoff
	n.ReadCaptureTrust = registry.ReadCaptureTrust
	n.CaptureControlFailure = a.RecordPinnedControlFailure
	n.CloseCaptureSource = a.ClosePreparationCaptureSource
	n.FenceCaptureSource = a.FencePreparationCaptureSource
	for _, provider := range ps {
		if adapter, ok := provider.(providers.NetworkCaptureAdapter); ok {
			var err error
			switch provider.Platform() {
			case "android":
				err = n.ConfigureAndroidCapture(netplane.AndroidCaptureConfig{Adapter: adapter, EngineInstance: registry.InstanceID})
			case "harmony":
				err = n.ConfigureHarmonyCapture(netplane.HarmonyCaptureConfig{Adapter: adapter, EngineInstance: registry.InstanceID})
			case "ios":
				err = n.ConfigureIOSPacketCapture(netplane.IOSPacketCaptureConfig{Adapter: adapter, EngineInstance: registry.InstanceID, EnsureControl: a.PrepareIOSAgentControl, CloseControl: a.CloseIOSAgentControl})
			}
			if err != nil {
				return err
			}
		}
	}
	routeAdapters := map[string]proxyroute.Adapter{}
	for _, provider := range ps {
		if adapter, ok := provider.(proxyroute.Adapter); ok {
			routeAdapters[provider.Platform()] = adapter
		}
	}
	n.Routes = proxyroute.New(db, routeAdapters, registry.InstanceID, n.ClaimProxyRoute, n.VerifyProxyListener)
	if err := configureIOSPreparation(ctx, n, a, c, registry.InstanceID); err != nil {
		return err
	}
	hostAdapters := map[string]devicehostroute.Adapter{}
	for _, provider := range ps {
		if adapter, ok := provider.(devicehostroute.Adapter); ok {
			hostAdapters[provider.Platform()] = adapter
		}
	}
	hostRoutes, err := devicehostroute.New(db, hostAdapters, registry.InstanceID)
	if err != nil {
		return err
	}
	// Upstream TLS trust is decided by the Engine per certificate chain: system
	// roots plus the single Vilox CA, hostname and chain always verified.
	hostRoutes.Roots = func() (*x509.CertPool, error) { return netplane.UpstreamRoots(db) }
	n.HostRoutes = hostRoutes
	if err := startup.run(ctx, "host_routes.recover", hostRoutes.Recover); err != nil {
		return err
	}
	defer func() { result = errors.Join(result, hostRoutes.CloseOwned(context.Background())) }()
	defer func() { result = errors.Join(result, n.Close()) }()
	if e = startup.run(ctx, "netplane.recover", n.Recover); e != nil {
		return e
	}
	if n.IOSPreparation != nil {
		if e = startup.run(ctx, "ios_preparation.recover", func(ctx context.Context) error {
			_, err := n.IOSPreparation.RecoverReadOnly(ctx)
			return err
		}); e != nil {
			return e
		}
	}
	if n.AndroidCapture != nil {
		if e = startup.run(ctx, "android_capture.recover", func(ctx context.Context) error {
			_, err := n.AndroidCapture.RecoverReadOnly(ctx)
			return err
		}); e != nil {
			return e
		}
	}
	if n.HarmonyCapture != nil {
		if e = startup.run(ctx, "harmony_capture.recover", n.HarmonyCapture.RecoverReadOnly); e != nil {
			return e
		}
	}
	if n.IOSPacketCapture != nil {
		if e = startup.run(ctx, "ios_packet_capture.recover", n.IOSPacketCapture.RecoverReadOnly); e != nil {
			return e
		}
	}

	streamCarriers := map[string]devicestream.Carrier{"ios": &providers.IOSDeviceStreamCarrier{Tool: providers.InstalledTool("xcrun")}}
	for _, provider := range ps {
		if carrier, ok := provider.(interface{ DeviceStreamCarrier() devicestream.Carrier }); ok {
			streamCarriers[provider.Platform()] = carrier.DeviceStreamCarrier()
		}
	}
	plugins := extensions.Manager{Root: db.Root, Kind: "cli"}
	decodeStreams := flowdecode.NewFlowStreamService(db, ev, n)
	if e = startup.run(ctx, "decoder_streams.recover", decodeStreams.RecoverReadOnly); e != nil {
		return e
	}
	defer func() { result = errors.Join(result, decodeStreams.Close(context.Background())) }()
	streams, streamErr := devicestream.New(db, streamCarriers, func(ctx context.Context, workspace, id, version, bridgeID string) (devicestream.Declaration, error) {
		plugin, release, err := plugins.Acquire(id, version)
		if err != nil {
			return devicestream.Declaration{}, err
		}
		defer release()
		for _, bridge := range plugin.DeviceBridges {
			if bridge.ID == bridgeID {
				raw, err := os.ReadFile(filepath.Join(plugin.Directory, "vilox-plugin.json"))
				if err != nil {
					return devicestream.Declaration{}, err
				}
				return devicestream.Declaration{DevicePort: bridge.DevicePort, ManifestSHA256: digest.Hash(raw)}, nil
			}
		}
		return devicestream.Declaration{}, errors.New("PLUGIN_BRIDGE_NOT_DECLARED")
	}, registry.InstanceID, providers.DeviceStreamOwnerObserver{})
	if streamErr != nil {
		return streamErr
	}
	if streamErr = startup.run(ctx, "device_streams.recover", streams.Recover); streamErr != nil {
		return streamErr
	}
	defer func() { result = errors.Join(result, streams.CloseOwned(context.Background())) }()
	sdk := appsdk.New(db, a, streams, plugins)
	if err := startup.run(ctx, "app_sdk.recover", sdk.Recover); err != nil {
		return err
	}
	defer func() { result = errors.Join(result, sdk.Close(context.Background())) }()
	supervisor := &workersup.Supervisor{Store: db, Node: c.node, Bootstrap: c.worker, Socket: c.socket}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), orchestrator.ShutdownTimeout)
		defer cancel()
		result = errors.Join(result, supervisor.Close(cleanup))
	}()
	if e = startup.run(ctx, "workers.recover", supervisor.Recover); e != nil {
		return e
	}
	orch := orchestrator.New(db, a, auth, ev, n, supervisor)
	orch.SDK = sdk
	if e = startup.run(ctx, "orchestrator.recover", orch.Recover); e != nil {
		return e
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	gateway := model.New(db, ev)
	defer gateway.Close()
	orch.SetModel(gateway)
	studioFinished := startup.begin("studio.open")
	studio, e := openStudio(c)
	studioFinished(e)
	if e != nil {
		return e
	}
	defer func() { result = errors.Join(result, studio.Close()) }()
	browserURL := ""
	origins := []string{"tauri://localhost", "http://tauri.localhost", "https://tauri.localhost"}
	if studio != nil {
		browserURL = studio.URL
		origins = append(origins, browserURL)
	}
	media, e := authority.NewMedia(a, c.scrcpy, origins)
	if e != nil {
		return e
	}
	defer media.Close()
	server := &api.Server{DecodeStreams: decodeStreams, Media: media, Store: db, Auth: auth, Authority: a, Orchestrator: orch, Net: n, HostRoutes: hostRoutes, SDK: sdk, Evidence: ev, Model: gateway, Socket: c.socket, OperatorSocket: client.OperatorSocket(c.socket)}
	// A committed reattach on a new connection generation drives the same
	// rebind executor for that device's existing Sessions.
	a.ConnectionChanged = server.AutoRebindDevice
	orch.RebindRunSession = server.RebindRunSession
	instance := runtimecontrol.Instance{RuntimeID: runtimecontrol.ID("runtime"), StoreID: storeIdentity.ID, StateRoot: c.root, Socket: c.socket, OperatorSocket: server.OperatorSocket, PID: os.Getpid(), StartedAt: store.Now(), Phase: "ready", ProtocolVersion: contracts.ProtocolVersion, SchemaHash: contracts.SchemaHash, WebURL: browserURL}
	if c.payloadManifest != "" {
		manifest, err := payload.Load(c.payloadManifest)
		if err != nil {
			return err
		}
		instance.PayloadID = manifest.InstallationID
	}

	lifecycle, e = runtimecontrol.NewLifecycle(c.paths, instance, server.RuntimeResources)
	if e != nil {
		return e
	}
	server.Runtime = lifecycle
	lifecycle.ShutdownTimeout = orchestrator.ShutdownTimeout
	lifecycle.SetShutdown(func(ctx context.Context) error {
		decodeErr := decodeStreams.Close(ctx)
		return errors.Join(decodeErr, shutdownEngine(ctx, orch, a, n, registry.Processes, db), hostRoutes.CloseOwned(ctx), streams.CloseOwned(ctx))
	}, cancel)
	var background sync.WaitGroup
	for _, task := range []func(){
		func() { a.Monitor(ctx) },
		func() { maintain(ctx, db, a, ev, n) },
		func() { db.MaintainWAL(ctx) },
	} {
		background.Go(task)
	}
	defer func() { cancel(); background.Wait() }()
	var browserDone <-chan error
	if studio != nil {
		browserDone = studio.Serve(cancel)
	}
	defer func() {
		_ = studio.Close()
		if browserDone != nil {
			result = errors.Join(result, <-browserDone)
		}
	}()
	e = server.Serve(ctx, func() error {
		if c.readySocket != "" {
			notification, done := context.WithTimeout(ctx, time.Second)
			defer done()
			if err := runtimecontrol.NotifyReady(notification, c.readySocket, instance); err != nil {
				log.Printf("startup notification unavailable for %s: %v", instance.RuntimeID, err)
			}
			startup.becameReady()
			return nil
		}
		err := json.NewEncoder(os.Stdout).Encode(map[string]any{"status": "ready", "socket": c.socket, "operatorSocket": server.OperatorSocket, "runtimeId": instance.RuntimeID, "storeId": instance.StoreID, "webURL": browserURL, "protocolVersion": contracts.ProtocolVersion})
		if err == nil {
			startup.becameReady()
		}
		return err
	})
	resources, resourceErr := server.RuntimeResources(context.Background())
	if resourceErr == nil {
		resourceErr = lifecycle.RecordPendingResources(resources)
	}
	return errors.Join(e, resourceErr, a.CheckShutdown(), registry.Processes.CheckShutdown(), checkRunShutdown(context.Background(), db))
}

func shutdownEngine(ctx context.Context, orch *orchestrator.Orchestrator, a *authority.Authority, n *netplane.Netplane, processes *providers.ManagedProcesses, db *store.Store) error {
	runErr := orch.Close(ctx)
	var sdkErr error
	if orch.SDK != nil {
		sdkErr = orch.SDK.Close(ctx)
	}
	// Capture retirement needs the current native control source. Keep it
	// available until Netplane confirms that its host producers have closed.
	if networkErr := n.Close(); networkErr != nil {
		return errors.Join(runErr, sdkErr, networkErr, a.CheckShutdown(), processes.CheckShutdown(), checkRunShutdown(ctx, db))
	}
	if err := a.CloseIdlePreparations(ctx); err != nil {
		// Pending device resources stay in the store and the stopped instance
		// receipt. Actual host producers and unparked runs still prevent exit.
		log.Printf("Device cleanup remains pending during Engine shutdown: %v", err)
	}
	return errors.Join(runErr, sdkErr, a.CheckShutdown(), processes.CheckShutdown(), checkRunShutdown(ctx, db))
}

func checkRunShutdown(ctx context.Context, db *store.Store) error {
	unsealed, err := db.HasUnparkedRuns(ctx)
	if err != nil {
		return err
	}
	if unsealed {
		return errors.New("RUN_SHUTDOWN_UNSEALED")
	}
	return nil
}
