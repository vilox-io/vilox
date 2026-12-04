package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"dev.vilox/engine/internal/api"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicestream"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/payload"
	"dev.vilox/engine/internal/protocolsource"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/providers/android"
	"dev.vilox/engine/internal/providers/harmony"
	"dev.vilox/engine/internal/providers/ios"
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
	if e = startup.run(ctx, "workspace.default", func(ctx context.Context) error {
		return api.EnsureDefaultWorkspace(ctx, db)
	}); e != nil {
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
	androidTool := providers.InstalledTool("adb")
	androidExecutor := ""
	if c.payloadManifest != "" {
		androidExecutor = filepath.Join(filepath.Dir(c.payloadManifest), "native", "vilox-device.apk")
	} else if c.scrcpy != "" {
		androidExecutor = filepath.Join(filepath.Dir(c.scrcpy), "vilox-device.apk")
	}
	ps := []providers.Provider{android.New(androidTool, registry, androidExecutor), iosProvider, harmonyProvider}
	providersByPlatform := map[string]providers.Provider{}
	for _, provider := range ps {
		providersByPlatform[provider.Platform()] = provider
	}
	providersFinished(nil)
	a := authority.New(ps)
	a.Emit = func(event map[string]any) {
		workspace, _ := event["workspaceId"].(string)
		kind, _ := event["type"].(string)
		deviceID, _ := event["deviceId"].(string)
		if err := db.Append(context.Background(), workspace, kind, deviceID, event); err != nil {
			log.Printf("emit %s: %v", kind, err)
		}
	}
	adapters := map[string]webview.Adapter{}
	for _, provider := range ps {
		if v, ok := provider.(interface{ WebViewAdapter() webview.Adapter }); ok {
			adapters[provider.Platform()] = v.WebViewAdapter()
		}
	}
	web := webview.New(db, ev, adapters)
	defer func() { result = errors.Join(result, web.Close(context.Background())) }()
	n := netplane.New(db, ev)
	plugins := extensions.Manager{Root: db.Root, Kind: "cli"}
	protocolSources, err := protocolsource.NewForUser(plugins)
	if err != nil {
		return err
	}
	n.Descriptors = protocolSources
	defer func() { result = errors.Join(result, n.Close()) }()
	n.ProxyPlatforms = providersByPlatform
	a.SetProxyPlanner(func(device contracts.Device) (contracts.DeviceProxy, bool) {
		proxy, err := n.DeviceProxyPlan(device)
		if err != nil {
			return contracts.DeviceProxy{}, false
		}
		return proxy, true
	})

	streamCarriers := map[string]devicestream.Carrier{"ios": &providers.IOSDeviceStreamCarrier{Tool: providers.InstalledTool("xcrun")}}
	for _, provider := range ps {
		if carrier, ok := provider.(interface{ DeviceStreamCarrier() devicestream.Carrier }); ok {
			streamCarriers[provider.Platform()] = carrier.DeviceStreamCarrier()
		}
	}
	streams := devicestream.New(streamCarriers, func(ctx context.Context, workspace, id, version, bridgeID string) (devicestream.Declaration, error) {
		plugin, release, err := plugins.Acquire(id)
		if err != nil {
			return devicestream.Declaration{}, err
		}
		defer release()
		for _, bridge := range plugin.DeviceBridges {
			if bridge.ID == bridgeID {
				return devicestream.Declaration{DevicePort: bridge.DevicePort}, nil
			}
		}
		return devicestream.Declaration{}, errors.New("PLUGIN_BRIDGE_NOT_DECLARED")
	}, a.LiveDevice)
	defer func() { result = errors.Join(result, streams.CloseAll(context.Background())) }()
	supervisor := &workersup.Supervisor{Store: db, Node: c.node, Bootstrap: c.worker, Socket: c.socket}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), orchestrator.ShutdownTimeout)
		defer cancel()
		result = errors.Join(result, supervisor.Close(cleanup))
	}()
	if e = startup.run(ctx, "runtime.reset", db.ResetRuntimeState); e != nil {
		return e
	}
	if e = startup.run(ctx, "network.ca", func(context.Context) error {
		_, err := netplane.EnsureHostCA(db)
		return err
	}); e != nil {
		return e
	}
	if e = startup.run(ctx, "network.mac-proxy", func(ctx context.Context) error {
		return netplane.RestoreMacSystemProxy(ctx, c.root)
	}); e != nil {
		return e
	}
	orch := orchestrator.New(db, a, ev, n, supervisor)
	orch.SetProviders(ps)
	orch.SetWebViews(web)
	orch.Protocol = protocolSources
	n.Descriptor = protocolSources.Descriptor
	n.AppCommit = orch.DeviceAppCommit
	if err := ctx.Err(); err != nil {
		return err
	}
	gateway := model.New(db, ev)
	defer gateway.Close()
	orch.SetModel(gateway)
	media, e := authority.NewMedia(a, c.scrcpy)
	if e != nil {
		return e
	}
	defer media.Close()
	logs, e := devicestream.NewLogs(a.Device, devicestream.LogTools{Android: androidTool, Harmony: harmonyTool, IOS: providers.InstalledTool("xcrun")})
	if e != nil {
		return e
	}
	defer logs.Close()
	server := &api.Server{Media: media, Logs: logs, Store: db, Authority: a, Orchestrator: orch, Net: n, Model: gateway, Protocol: protocolSources, Socket: c.socket, OperatorSocket: client.OperatorSocket(c.socket)}
	orch.EnsureRunNetwork = server.EnsureRunNetwork
	orch.RecordLogs = logs.Record
	studioFinished := startup.begin("studio.open")
	studio, e := openStudio(c, media.ServeScreen)
	studioFinished(e)
	if e != nil {
		return e
	}
	defer func() { result = errors.Join(result, studio.Close()) }()
	browserURL := ""
	if studio != nil {
		browserURL = studio.URL
	}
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
		return errors.Join(shutdownEngine(ctx, orch, n, registry.Processes, db), streams.CloseAll(ctx))
	}, cancel)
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
	return e
}

func shutdownEngine(ctx context.Context, orch *orchestrator.Orchestrator, n *netplane.Netplane, processes *providers.ManagedProcesses, db *store.Store) error {
	processErr := processes.StopAll(ctx)
	macErr := netplane.RestoreMacSystemProxy(ctx, db.Root)
	runErr := orch.Close(ctx)
	return errors.Join(processErr, macErr, runErr, n.Close())
}
