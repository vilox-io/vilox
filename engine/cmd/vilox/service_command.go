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
func serviceCommand(root string, args []string) int {
	usage := "vilox service install | uninstall | status"
	if len(args) != 1 {
		return usageError(usage)
	}
	operation, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	paths, err := runtimecontrol.DefaultPaths()
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	var state runtimecontrol.ServiceState
	switch args[0] {
	case "install":
		state, err = paths.ServiceInstall(operation)
	case "uninstall":
		state, err = paths.ServiceUninstall(operation)
	case "status":
		state, err = paths.ServiceStatus(operation)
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
	return "vilox service install | uninstall | status\n  Manage the login-resident Engine service (launchd). Runs locally; never contacts the Engine.\n"
}
