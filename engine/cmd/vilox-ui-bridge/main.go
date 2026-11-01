// vilox-ui-bridge exposes an already running, authenticated Engine to the local development UI.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/runtimecontrol"
	"dev.vilox/engine/internal/webui"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(runBridge(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func runBridge(ctx context.Context, args []string, output, errorsOutput io.Writer) int {
	flags := flag.NewFlagSet("vilox-ui-bridge", flag.ContinueOnError)
	flags.SetOutput(errorsOutput)
	root := flags.String("state", client.DefaultRoot(), "state of the already running local Engine")
	origin := flags.String("origin", "http://127.0.0.1:5123", "exact development UI origin")
	listen := flags.String("listen", "127.0.0.1:0", "loopback endpoint")
	if flags.Parse(args) != nil || flags.NArg() != 0 {
		return 64
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		fmt.Fprintln(errorsOutput, "loopback endpoint required")
		return 64
	}
	launch, err := runtimecontrol.NewLaunch(*root, "")
	if err != nil {
		fmt.Fprintln(errorsOutput, err)
		return 69
	}
	startup, stop := runtimecontrol.StartupContext(ctx)
	defer stop()
	c, err := runtimecontrol.Connect(startup, launch, false)
	if err != nil {
		fmt.Fprintln(errorsOutput, "matching authenticated Engine required:", err)
		return 69
	}
	defer c.HTTP.CloseIdleConnections()
	status, err := c.Call(startup, "studio.status", "", map[string]any{})
	var info struct{ ProtocolVersion, SchemaHash string }
	if err != nil || json.Unmarshal(status, &info) != nil || info.ProtocolVersion != contracts.ProtocolVersion || info.SchemaHash != contracts.SchemaHash {
		fmt.Fprintln(errorsOutput, "matching authenticated Engine required")
		return 69
	}
	mux, err := webui.Handler(c, *origin, "", nil)
	if err != nil {
		fmt.Fprintln(errorsOutput, err)
		return 64
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fmt.Fprintln(errorsOutput, err)
		return 69
	}
	defer ln.Close()
	fmt.Fprintln(output, "http://"+ln.Addr().String())
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 1 << 16}
	stopServer := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stopServer()
	if err = server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(errorsOutput, "development bridge stopped:", err)
		return 69
	}
	if ctx.Err() != nil {
		return 130
	}
	return 0
}
