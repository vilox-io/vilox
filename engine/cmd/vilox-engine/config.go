package main

import (
	"encoding/hex"
	"errors"
	"flag"
	"net"
	"path/filepath"
	"strings"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/payload"
	"dev.vilox/engine/internal/runtimecontrol"
)

type config struct {
	paths                   runtimecontrol.Paths
	root                    string
	socket                  string
	scrcpy                  string
	iosWebInspectorHelper   string
	worker                  string
	payloadManifest         string
	webAddress              string
	webAssets               string
	node                    string
	iosProxyComponent       string
	iosProxyComponentSHA256 string
	readySocket             string
}

// Parsing validates configuration before the Engine opens state or starts any
// domain recovery. Filesystem preparation belongs to runEngine under its owner.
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
	flags.StringVar(&c.iosWebInspectorHelper, "ios-webinspector-helper", "", "matching payload iOS WebInspector helper")
	flags.StringVar(&c.worker, "worker", "", "matching worker bootstrap")
	flags.StringVar(&c.payloadManifest, "payload-manifest", "", "exact packaged runtime manifest")
	flags.StringVar(&c.iosProxyComponent, "ios-proxy-component", "", "absolute pinned macOS proxy configuration component")
	flags.StringVar(&c.iosProxyComponentSHA256, "ios-proxy-component-sha256", "", "exact macOS proxy configuration component SHA-256")
	flags.StringVar(&c.webAddress, "web-listen", "", "loopback Studio endpoint (for example 127.0.0.1:5123)")
	flags.StringVar(&c.webAssets, "web-assets", "", "built Studio UI directory")
	flags.StringVar(&c.node, "node", "node", "Node runtime path")
	if err = flags.Parse(args); err != nil {
		return config{}, err
	}
	if flags.NArg() != 0 {
		return config{}, errors.New("UNEXPECTED_ARGUMENTS")
	}
	if (c.iosProxyComponent == "") != (c.iosProxyComponentSHA256 == "") {
		return config{}, errors.New("IOS_PROXY_COMPONENT_OPTIONS_REQUIRED_TOGETHER")
	}
	if c.iosProxyComponent != "" && (!filepath.IsAbs(c.iosProxyComponent) || !iosProxyDigestValid(c.iosProxyComponentSHA256)) {
		return config{}, errors.New("IOS_PROXY_COMPONENT_OPTIONS_INVALID")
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
		return config{}, errors.New("RUNTIME_REGISTRY_OVERRIDE_DENIED")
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
	return c, nil
}

func iosProxyDigestValid(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
