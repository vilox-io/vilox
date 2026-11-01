package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	productcli "dev.vilox/engine/internal/cli"
	"dev.vilox/engine/internal/contracts"
)

func testCommand(root, socket, workspace string, args []string, timeout time.Duration) int {
	options, err := productcli.ParseTest(args)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 64
	}
	if workspace == "" {
		fmt.Fprintln(os.Stderr, "--workspace is required for test")
		return 64
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	c, err := connectEngineContext(ctx, root, socket, true)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	defer c.HTTP.CloseIdleConnections()
	raw, err := productcli.StartTest(ctx, c, workspace, options)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	raw, err = waitForRun(ctx, c, workspace, raw)
	if err != nil {
		writeRunWaitError(os.Stderr, raw, err)
		return cliErrorExit(err)
	}
	fmt.Println(string(raw))
	var run contracts.Run
	if json.Unmarshal(raw, &run) != nil {
		return 70
	}
	exit, err := runVerdictExit(ctx, c, workspace, run)
	if err != nil {
		writeRunWaitError(os.Stderr, raw, err)
		return cliErrorExit(err)
	}
	return exit
}
