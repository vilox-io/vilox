package main

import (
	"context"
	"encoding/json"
	"os"
	"os/signal"
	"syscall"

	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
)

// The service commands act on this machine's launchd registration. They never
// route through the operator RPC: uninstall stops the Engine it would be
// talking to, and install must work while no Engine runs at all.
func serviceCommand(launch runtimecontrol.Launch, args []string) int {
	usage := serviceHelpText()
	if len(args) != 1 {
		return usageError(usage)
	}
	operation, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	var state runtimecontrol.ServiceState
	switch args[0] {
	case "install":
		state, err = launch.ServiceInstall(operation)
	case "uninstall":
		state, err = launch.Paths.ServiceUninstall(operation)
	case "status":
		state, err = launch.Paths.ServiceStatus(operation)
	default:
		return usageError(usage)
	}
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	_ = json.NewEncoder(os.Stdout).Encode(state)
	return 0
}

func serviceHelpText() string {
	return "vilox service install | uninstall | status\n  Manage the local login service (launchd). Install uses the selected state and socket. Status and uninstall address the registered job.\n"
}
