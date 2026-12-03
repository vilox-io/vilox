package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

func reproOpenCommand(root, socket, workspace string, args []string, output io.Writer) int {
	archive := ""
	switch {
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		archive = args[0]
	case len(args) == 2 && args[0] == "--path":
		archive = args[1]
	default:
		fmt.Fprintln(os.Stderr, "usage: vilox repro open <zip> [--workspace ID]")
		return 64
	}
	if workspace == "" {
		fmt.Fprintln(os.Stderr, "--workspace is required for repro open")
		return 64
	}
	absolute, err := filepath.Abs(archive)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 74
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client, err := connectEngineContext(ctx, root, socket, true)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	defer client.HTTP.CloseIdleConnections()
	result, err := client.Call(ctx, "repro.import", workspace, map[string]any{"path": absolute})
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	if err = json.NewEncoder(output).Encode(result); err != nil {
		return 74
	}
	return 0
}
