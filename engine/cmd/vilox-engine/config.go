package main

import (
	"errors"
	"flag"
	"net"
	"os"
	"path/filepath"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/payload"
	"dev.vilox/engine/internal/runtimecontrol"
)

type config struct {
	paths           runtimecontrol.Paths
	root            string
	socket          string
	scrcpy          string
	iosWebInspector string
	iosSysExtHost   string
	worker          string
	payloadManifest string
	webAddress      string
	webAssets       string
	node            string
	readySocket     string
}

// version is this daemon's own payload version, the fact the update loop
// compares the active pointer against. Empty for a source checkout: such an
// engine never updates itself, exactly the released-builds-only guard.
func (c config) version() string {
	if c.payloadManifest == "" {
		return ""
	}
	manifest, err := payload.Load(c.payloadManifest)
	if err != nil {
		return ""
	}
	return manifest.Version
}

// Parsing validates configuration before the Engine opens state or assembles
// any domain services. Filesystem preparation belongs to runEngine.
func parseConfig(args []string) (config, error) {
	paths, err := runtimecontrol.DefaultPaths()
	if err != nil {
		return config{}, err
	}
	c := config{paths: paths}
	flags := flag.NewFlagSet("vilox-engine", flag.ContinueOnError)
	runtimeRoot := flags.String("runtime-root", paths.Root, "per-user runtime registry")
	flags.StringVar(&c.readySocket, "ready-socket", "", "one-shot local startup receipt socket")
	flags.StringVar(&c.root, "state", client.DefaultRoot(), "Vilox Engine state directory")
	flags.StringVar(&c.socket, "socket", "", "restricted local control socket")
	flags.StringVar(&c.scrcpy, "scrcpy", "", "pinned scrcpy preview artifact")
	flags.StringVar(&c.iosWebInspector, "ios-webinspector", "", "matching payload iOS WebInspector")
	flags.StringVar(&c.iosSysExtHost, "ios-sysext-host", "", "matching payload iOS simulator capture host app")
	flags.StringVar(&c.worker, "worker", "", "matching worker bootstrap")
	flags.StringVar(&c.payloadManifest, "payload-manifest", "", "exact packaged runtime manifest")
	flags.StringVar(&c.webAddress, "web-listen", "", "loopback Studio endpoint (for example 127.0.0.1:5123)")
	flags.StringVar(&c.webAssets, "web-assets", "", "built Studio UI directory")
	flags.StringVar(&c.node, "node", "node", "Node runtime path")
	if err = flags.Parse(args); err != nil {
		return config{}, err
	}
	if flags.NArg() != 0 {
		return config{}, errors.New("UNEXPECTED_ARGUMENTS")
	}
	if c.readySocket != "" && !filepath.IsAbs(c.readySocket) {
		return config{}, errors.New("RUNTIME_READY_SOCKET_INVALID")
	}
	if (c.webAddress == "") != (c.webAssets == "") {
		return config{}, errors.New("WEB_OPTIONS_REQUIRED_TOGETHER")
	}
	if c.webAddress != "" {
		host, _, err := net.SplitHostPort(c.webAddress)
		if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
			return config{}, errors.New("WEB_LOOPBACK_REQUIRED")
		}
	}
	if *runtimeRoot != paths.Root {
		root, err := filepath.Abs(*runtimeRoot)
		if err != nil {
			return config{}, err
		}
		c.paths = runtimecontrol.Paths{Root: root}
	}
	if c.payloadManifest != "" {
		if _, err = payload.Load(c.payloadManifest); err != nil {
			return config{}, err
		}
	}
	c.root, err = filepath.Abs(c.root)
	if err != nil {
		return config{}, err
	}
	if c.socket == "" {
		c.socket = client.Socket(c.root)
	}
	// The launcher form: started with no payload manifest and no explicit
	// binary tooling, the daemon resolves the published payload itself. This
	// is what the launchd service runs — the plist's stable path outlives any
	// one versions/ tree, so the binary reads the active pointer exactly the
	// way the demand-start launcher does. A source checkout unchanged: an
	// explicit --node/--worker pair still means development layout.
	if c.payloadManifest == "" && c.worker == "" && c.scrcpy == "" && c.iosWebInspector == "" {
		launch := runtimecontrol.Launch{Paths: paths, State: c.root}
		if resolveErr := launch.ResolveActive(); resolveErr == nil {
			c.payloadManifest = launch.Payload
			c.node = launch.Node
			c.worker = launch.Worker
			c.scrcpy = launch.Scrcpy
			c.iosWebInspector = launch.IOSWebInspector
			c.iosSysExtHost = launch.IOSSysExtHost
			if c.webAssets == "" {
				c.webAssets = launch.WebAssets
			}
			if _, err = payload.Load(c.payloadManifest); err != nil {
				return config{}, err
			}
		} else if !os.IsNotExist(resolveErr) {
			return config{}, resolveErr
		}
	}
	return c, nil
}
