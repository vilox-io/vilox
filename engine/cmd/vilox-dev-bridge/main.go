// vilox-dev-bridge exposes an already running, authenticated Engine to the local development UI.
package main

import (
	"context"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/webui"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"
)

func main() {
	root := flag.String("state", client.DefaultRoot(), "state of the already running local Engine")
	origin := flag.String("origin", "http://127.0.0.1:5123", "exact development UI origin")
	listen := flag.String("listen", "127.0.0.1:0", "loopback endpoint")
	flag.Parse()
	token, e := client.Credentials(*root, "desktop")
	if e != nil {
		panic("Engine desktop credentials unavailable")
	}
	c := client.New(client.Socket(*root), token)
	status, e := c.Call(context.Background(), "studio.status", "", map[string]any{})
	var info map[string]any
	if e != nil || json.Unmarshal(status, &info) != nil || info["protocolVersion"] != contracts.ProtocolVersion || info["schemaHash"] != contracts.SchemaHash {
		panic("matching authenticated Engine required")
	}
	host, _, e := net.SplitHostPort(*listen)
	if e != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		panic("loopback endpoint required")
	}
	mux, e := webui.Handler(c, *origin, "", nil)
	if e != nil {
		panic(e)
	}
	ln, e := net.Listen("tcp", *listen)
	if e != nil {
		panic(e)
	}
	fmt.Println("http://" + ln.Addr().String())
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 1 << 16}
	if e = server.Serve(ln); e != nil && e != http.ErrServerClosed {
		fmt.Fprintln(os.Stderr, "development bridge stopped")
		os.Exit(1)
	}
}
