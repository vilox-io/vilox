package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/agentloop"
	"github.com/vilox-io/vilox/engine/internal/api"
	"github.com/vilox-io/vilox/engine/internal/authority"
	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/deviceendpoint"
	"github.com/vilox-io/vilox/engine/internal/devicestream"
	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/evidence"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/handoff"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
	"github.com/vilox-io/vilox/engine/internal/protocolsource"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/providers/android"
	"github.com/vilox-io/vilox/engine/internal/providers/harmony"
	"github.com/vilox-io/vilox/engine/internal/providers/ios"
	"github.com/vilox-io/vilox/engine/internal/recording"
	"github.com/vilox-io/vilox/engine/internal/resources"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/webview"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

func runEngine(ctx context.Context, cancel context.CancelFunc, c config) (result error) {
	startup := newStartupMetrics(slog.Default(), time.Now)
	defer func() { startup.finish(result) }()
	version, buildID := c.payloadIdentity()
	if err := c.paths.Prepare(c.root); err != nil {
		return err
	}
	// A handover child inherits the engine lock from the daemon that spawned
	// it: the registry never opens across the swap. Every other start takes
	// the lock itself, and a second engine for the same state directory fails
	// here as it always has. Adoption must happen before any spawn — once a
	// worker or provider process exists, the lock would leak into it.
	var lock *runtimecontrol.Lock
	var e error
	inherited := inheritedLockFD()
	if inherited >= 0 {
		lock = runtimecontrol.AdoptLock(inherited)
		if lock == nil {
			return errors.New("RUNTIME_LOCK_INHERIT_INVALID")
		}
		syscall.CloseOnExec(inherited)
	} else {
		lock, e = c.paths.Lock(ctx, "engine", false)
	}
	if e != nil {
		return e
	}
	defer lock.Close()
	// Only a child sharing the parent's engine lock can take its listeners.
	// A failed take must exit before touching live state or probing socket paths.
	var taken *handoff.Taken
	if inherited >= 0 {
		if e = os.Unsetenv(engineLockInheritEnv); e != nil {
			return e
		}
		taken, e = handoff.Take(c.paths.Root, handoff.Hello{PID: os.Getpid(), Version: version}, c.webAddress != "", 10*time.Second)
		if e != nil {
			return e
		}
		if taken == nil {
			return errors.New("UPDATE_HANDOVER_OFFER_MISSING")
		}
		defer taken.Close()
	}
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
	// An empty list after the user removed the example is a valid choice.
	// Seed only once, before marking the data store as initialized.
	if _, e = db.Get(ctx, "store_identity", "active", &storeIdentity); errors.Is(e, store.ErrNotFound) {
		if e = startup.run(ctx, "workspace.default", func(ctx context.Context) error {
			var payloadDir string
			if c.payloadManifest != "" {
				payloadDir = filepath.Dir(c.payloadManifest)
			}
			return api.EnsureDefaultWorkspace(ctx, db, payloadDir)
		}); e != nil {
			return e
		}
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
	iosProvider.WebInspector = c.iosWebInspector
	harmonyTool, harmonyToolErr := providers.InstalledToolE("hdc")
	harmonyProvider := harmony.New(harmonyTool, registry)
	harmonyProvider.ToolFailure = harmonyToolErr
	androidTool := providers.InstalledTool("adb")
	androidExecutor := ""
	if c.payloadManifest != "" {
		nativeDir := filepath.Join(filepath.Dir(c.payloadManifest), "native")
		payloadDir := filepath.Dir(c.payloadManifest)
		androidExecutor = filepath.Join(nativeDir, "vilox-device.apk")
		// The Harmony executor ships unsigned; device preparation signs frozen
		// copies with the operator's local DevEco debug material, exactly like
		// the physical iOS Runner's local re-signing path.
		harmonyProvider.ExecutorArtifact = filepath.Join(nativeDir, "harmony", "entry-default-unsigned.hap")
		harmonyProvider.ExecutorTestArtifact = filepath.Join(nativeDir, "harmony", "entry-ohosTest-unsigned.hap")
		iosProvider.ExecutorArtifactSimulator = filepath.Join(nativeDir, "ios-simulator", "vilox-simulator.xctestrun")
		// The physical iOS executor ships unsigned; preparation re-signs one
		// frozen copy with the operator's local material through the packaged
		// brand-runner.py. A payload built --without-ios-physical leaves
		// physical preparation to an explicit artifact, exactly like a bare
		// engine without a payload.
		iosProvider.RunnerBrandScript = filepath.Join(payloadDir, "templates", "ios", "brand-runner.py")
		physical := filepath.Join(nativeDir, "ios-physical", "vilox-physical.xctestrun")
		if info, statErr := os.Stat(physical); statErr == nil && info.Mode().IsRegular() {
			iosProvider.ExecutorArtifactPhysical = physical
		}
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
	// Runner-death recovery is the authority's preparation engine driven from
	// the registry's transport evidence. The registry exists before the
	// authority, so the delegate is injected here rather than imported — the
	// same construction order that keeps the providers themselves decoupled.
	registry.SetRepreparer(a.ReprepareDevice)
	if rows, err := db.List(ctx, "device_alias", ""); err != nil {
		return err
	} else {
		aliases := map[string]string{}
		for _, raw := range rows {
			var alias struct {
				DeviceID string `json:"deviceId"`
				Alias    string `json:"alias"`
			}
			if contracts.DecodeJSON(raw, &alias) == nil && alias.DeviceID != "" && alias.Alias != "" {
				aliases[alias.DeviceID] = alias.Alias
			}
		}
		a.SetAliases(aliases)
	}
	a.SaveAlias = func(ctx context.Context, deviceID, name string) error {
		return db.Batch(ctx, []store.Doc{{Kind: "device_alias", ID: deviceID, Value: map[string]string{"deviceId": deviceID, "alias": name}}}, "", "", nil)
	}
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
	web := webview.New(ev, adapters)
	defer func() { result = errors.Join(result, web.Close(context.Background())) }()
	// Provider processes and platform forwards belong to this Engine process.
	// Release them on every exit path, including a signal that never reaches
	// engine.stop.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), orchestrator.ShutdownTimeout)
		defer cancel()
		result = errors.Join(result, registry.Processes.StopAll(cleanup), harmonyProvider.Close(cleanup))
	}()
	n := netplane.New(db, ev)
	plugins := extensions.Manager{Root: db.Root, Kind: "cli", WorkspaceStore: db}
	protocolSources, err := protocolsource.NewForUser(plugins)
	if err != nil {
		return err
	}
	catalogSources := api.NewCatalogRegistry(c.root)
	resourceManager := resources.New(c.root, catalogSources, protocolSources)
	protocolSources.Resources = resourceManager
	protocolSources.Store = &envvars.Service{Store: db}
	n.Descriptors = protocolSources
	defer func() { result = errors.Join(result, n.Close()) }()
	n.ProxyPlatforms = providersByPlatform
	n.LiveDevice = a.LiveDevice
	n.AcquireDevice = a.AcquireDevice
	n.NativeSequence = a.NextNativeSequence
	a.SetProxyPlanner(func(device contracts.Device) (contracts.DeviceProxy, bool) {
		proxy, err := n.DeviceProxyPlan(device)
		if err != nil {
			return contracts.DeviceProxy{}, false
		}
		return proxy, true
	})
	a.SetCAReadiness(n.CAReadiness)
	supervisor := &workersup.Supervisor{Store: db, Node: c.node, Bootstrap: c.worker, Socket: c.socket}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), orchestrator.ShutdownTimeout)
		defer cancel()
		result = errors.Join(result, supervisor.Close(cleanup))
	}()
	if taken == nil {
		if e = startup.run(ctx, "workers.cleanup", func(context.Context) error {
			return supervisor.CleanupTemporary()
		}); e != nil {
			return e
		}
		if e = startup.run(ctx, "runtime.reset", db.ResetRuntimeState); e != nil {
			return e
		}
	}
	if e = startup.run(ctx, "network.ca", func(context.Context) error {
		_, err := netplane.HostCA(db)
		return err
	}); e != nil {
		return e
	}
	if taken == nil {
		interruptAbandonedRuns(ctx, db)
		if e = agentloop.InterruptAbandoned(ctx, db); e != nil {
			return e
		}
		if e = startup.run(ctx, "network.mac-proxy", func(ctx context.Context) error {
			return netplane.RestoreMacSystemProxy(ctx, c.root)
		}); e != nil {
			return e
		}
	}
	orch := orchestrator.New(db, a, ev, n, supervisor)
	orch.RuntimeVersion, orch.RuntimeBuildID = version, buildID
	orch.SetProviders(ps)
	orch.Endpoints = deviceendpoint.New(orch.Providers)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), orchestrator.ShutdownTimeout)
		defer cancel()
		result = errors.Join(result, orch.Endpoints.CloseAll(cleanup))
	}()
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
	go serveRetention(ctx, db)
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
	server := &api.Server{Media: media, Logs: logs, Store: db, Evidence: ev, Authority: a, Orchestrator: orch, Net: n, Model: gateway, Protocol: protocolSources, Resources: resourceManager, CatalogSources: catalogSources, Socket: c.socket, OperatorSocket: client.OperatorSocket(c.socket)}
	var inheritedStudio *net.TCPListener
	if taken != nil {
		server.Inherited = &api.InheritedListeners{Restricted: taken.Restricted, Operator: taken.Operator}
		inheritedStudio = taken.Studio
	}
	orch.StartBatchLogs = func(ctx context.Context, deviceID string) orchestrator.BatchLogSession {
		return logs.StartBatch(ctx, deviceID)
	}
	studioFinished := startup.begin("studio.open")
	studio, e := openStudio(c, inheritedStudio, media.ServeVideo,
		func(ctx context.Context, deviceID, bundleID string, signing providers.HarmonySigningConfig) error {
			device, err := a.LiveDevice(ctx, deviceID)
			if err != nil {
				return err
			}
			if bundleID != "" {
				return harmonyProvider.ImportAppSigning(ctx, device, bundleID, signing)
			}
			return harmonyProvider.ImportExecutorSigning(ctx, device, signing)
		})
	studioFinished(e)
	if e != nil {
		return e
	}
	defer func() { result = errors.Join(result, studio.Close()) }()
	browserURL := ""
	if studio != nil {
		browserURL = studio.URL
	}
	instance := runtimecontrol.Instance{RuntimeID: runtimecontrol.ID("runtime"), StoreID: storeIdentity.ID, StateRoot: c.root, Socket: c.socket, OperatorSocket: server.OperatorSocket, PID: os.Getpid(), StartedAt: store.Now(), Version: version, BuildID: buildID, Phase: "ready", ProtocolVersion: contracts.ProtocolVersion, SchemaHash: contracts.SchemaHash, WebURL: browserURL}
	// The update loop watches the published pointer, never its own binary:
	// vilox versions live in immutable trees, so "a newer build exists" is
	// active.json naming another build. The loop runs for managed payloads.
	loop := newUpdater()
	server.Updater = loop
	var browserDone <-chan error
	if studio != nil {
		browserDone, e = studio.Serve(cancel)
		if e != nil {
			return e
		}
	}
	defer func() {
		_ = studio.Close()
		if browserDone != nil {
			result = errors.Join(result, <-browserDone)
		}
	}()
	e = server.Serve(ctx, func() error {
		lifecycle, e = runtimecontrol.NewLifecycle(c.paths, instance)
		if e != nil {
			return e
		}
		server.Runtime = lifecycle
		lifecycle.ShutdownTimeout = orchestrator.ShutdownTimeout
		lifecycle.SetShutdown(func(ctx context.Context) error {
			return errors.Join(shutdownEngine(ctx, orch, n, registry.Processes, db), harmonyProvider.Close(ctx))
		}, cancel)
		if taken != nil {
			if err := taken.Ack(); err != nil {
				return err
			}
		}
		if buildID != "" {
			rt := &updateRuntime{
				paths:     c.paths,
				config:    c,
				lifecycle: lifecycle,
				server:    server,
				idle:      func() bool { return !a.AnySessionHeld() && !n.CaptureBusy() && !recording.Default.Active() },
				lock:      lock,
				studio:    studio,
				version:   version,
				buildID:   buildID,
			}
			go loop.serve(ctx, rt)
		}
		if taken != nil {
			startup.becameReady()
			return nil
		}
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
	runErr := orch.Close(ctx)
	macErr := netplane.RestoreMacSystemProxy(ctx, db.Root)
	// Restoring a physical device's Wi-Fi proxy still needs its live runner.
	captureErr := n.Close()
	return errors.Join(runErr, macErr, captureErr, processes.StopAll(ctx))
}
