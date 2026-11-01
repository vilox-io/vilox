package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"dev.vilox/engine/internal/api"
	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/devicehostroute"
	"dev.vilox/engine/internal/evidence"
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
	db, e := store.Open(c.root)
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
	ps := []providers.Provider{android.New(providers.InstalledTool("adb"), registry), ios.New(providers.InstalledTool("xcrun"), registry), harmony.New(providers.InstalledTool("hdc"), registry)}
	a := authority.New(db, ev, ps)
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
	if e = a.Recover(ctx); e != nil {
		return e
	}
	n := netplane.New(db, ev)
	routeAdapters := map[string]proxyroute.Adapter{}
	for _, provider := range ps {
		if adapter, ok := provider.(proxyroute.Adapter); ok {
			routeAdapters[provider.Platform()] = adapter
		}
	}
	n.Routes = proxyroute.New(db, routeAdapters, registry.InstanceID, n.ClaimProxyRoute, n.VerifyProxyListener)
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
	if err := hostRoutes.Recover(ctx); err != nil {
		return err
	}
	defer func() { result = errors.Join(result, hostRoutes.CloseOwned(context.Background())) }()
	defer func() { result = errors.Join(result, n.Close()) }()
	if e = n.Recover(ctx); e != nil {
		return e
	}
	supervisor := &workersup.Supervisor{Store: db, Node: c.node, Bootstrap: c.worker, Socket: c.socket}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), orchestrator.ShutdownTimeout)
		defer cancel()
		result = errors.Join(result, supervisor.Close(cleanup))
	}()
	if e = supervisor.Recover(ctx); e != nil {
		return e
	}
	orch := orchestrator.New(db, a, auth, ev, n, supervisor)
	if e = orch.Recover(ctx); e != nil {
		return e
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	gateway := model.New(db, ev)
	defer gateway.Close()
	orch.SetModel(gateway)
	studio, e := openStudio(c)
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
	server := &api.Server{Media: media, Store: db, Auth: auth, Authority: a, Orchestrator: orch, Net: n, HostRoutes: hostRoutes, Evidence: ev, Model: gateway, Socket: c.socket, OperatorSocket: client.OperatorSocket(c.socket)}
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
		return errors.Join(shutdownEngine(ctx, orch, a, n, registry.Processes, db), hostRoutes.CloseOwned(ctx))
	}, cancel)
	var background sync.WaitGroup
	for _, task := range []func(){
		func() { a.Monitor(ctx) },
		func() { maintain(ctx, db, a, ev, n) },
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
			return nil
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"status": "ready", "socket": c.socket, "operatorSocket": server.OperatorSocket, "runtimeId": instance.RuntimeID, "storeId": instance.StoreID, "webURL": browserURL, "protocolVersion": contracts.ProtocolVersion})
	})
	resources, resourceErr := server.RuntimeResources(context.Background())
	if resourceErr == nil {
		resourceErr = lifecycle.RecordPendingResources(resources)
	}
	return errors.Join(e, resourceErr, a.CheckShutdown(), registry.Processes.CheckShutdown(), checkRunShutdown(context.Background(), db))
}

func shutdownEngine(ctx context.Context, orch *orchestrator.Orchestrator, a *authority.Authority, n *netplane.Netplane, processes *providers.ManagedProcesses, db *store.Store) error {
	runErr := orch.Close(ctx)
	if err := a.CloseIdlePreparations(ctx); err != nil {
		// Pending device resources stay in the store and the stopped instance
		// receipt. Actual host producers and unsealed runs still prevent exit.
		log.Printf("Device cleanup remains pending during Engine shutdown: %v", err)
	}
	return errors.Join(runErr, n.Close(), a.CheckShutdown(), processes.CheckShutdown(), checkRunShutdown(ctx, db))
}

func checkRunShutdown(ctx context.Context, db *store.Store) error {
	unsealed, err := db.HasUnsealedRuns(ctx)
	if err != nil {
		return err
	}
	if unsealed {
		return errors.New("RUN_SHUTDOWN_UNSEALED")
	}
	return nil
}
