package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/errs"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
	"github.com/vilox-io/vilox/engine/internal/selfupdate"
)

// vilox update runs the update chain in the local CLI process: check the feed,
// download, verify, stage and publish through runtimecontrol.Install — then,
// and only then, nudge the Engine over the operator socket. The Engine never
// downloads or replaces its own payload bytes.
func updateCommand(root, socket string, args []string, managed bool) int {
	flags := flag.NewFlagSet("update", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	runtimeDir := flags.String("runtime", "", "verified payload directory to publish instead of a feed download")
	if flags.Parse(args) != nil || flags.NArg() != 0 {
		return usageError("vilox update [--runtime DIR]")
	}
	operation, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	paths, err := runtimecontrol.DefaultPaths()
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	budget, cancelInstall := context.WithTimeout(operation, 5*time.Minute)
	defer cancelInstall()
	source := *runtimeDir
	if source == "" {
		release, latestErr := selfupdate.Latest(budget)
		if latestErr != nil {
			writeCLIError(os.Stderr, latestErr)
			return cliErrorExit(latestErr)
		}
		var active runtimecontrol.Installed
		readErr := paths.Read("active", &active)
		if readErr != nil && !os.IsNotExist(readErr) {
			writeCLIError(os.Stderr, readErr)
			return cliErrorExit(readErr)
		}
		if readErr == nil && !selfupdate.Newer(release.Version, active.Version) {
			return reportUpdate(paths, active, managed, true, nil, nil)
		}
		staged, stageErr := selfupdate.Stage(budget, release, filepath.Join(paths.Root, "versions"))
		if stageErr != nil {
			writeCLIError(os.Stderr, stageErr)
			return cliErrorExit(stageErr)
		}
		source = staged
		defer os.RemoveAll(filepath.Dir(staged))
	}
	// InstallUpdate publishes beside a running Engine: the versions/ tree is
	// immutable under a live process, and whether the Engine restarts into the
	// new build is the update state machine's call, never the installer's.
	installed, err := paths.InstallUpdate(budget, source)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	ctx, cancel := context.WithTimeout(operation, 10*time.Second)
	defer cancel()
	update, notifyErr := notifyEngine(ctx, root, socket)
	return reportUpdate(paths, installed, managed, false, update, notifyErr)
}

func notifyEngine(ctx context.Context, root, socket string) (*contracts.UpdateStatus, error) {
	if socket == "" {
		socket = client.Socket(root)
	}
	launch, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		return nil, err
	}
	connection, err := runtimecontrol.Connect(ctx, launch, false)
	if os.IsNotExist(err) || errs.HasCode(err, "ENGINE_STOPPED") {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer connection.HTTP.CloseIdleConnections()
	body, err := connection.Call(ctx, "engine.update", "", map[string]any{})
	if err != nil {
		return nil, err
	}
	var update contracts.UpdateStatus
	if json.Unmarshal(body, &update) != nil || update.State == "" {
		return nil, errors.New("UPDATE_RESPONSE_INVALID")
	}
	return &update, nil
}

func reportUpdate(paths runtimecontrol.Paths, installed runtimecontrol.Installed, managed, current bool, update *contracts.UpdateStatus, notifyErr error) int {
	active, cli, err := activeCLI(paths, "")
	if err == nil && active != installed {
		err = errors.New("UPDATE_SELECTION_CHANGED: another installation changed the active runtime")
	}
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	out := map[string]any{
		"installed": installed,
		"cli":       cli,
		"restarted": false,
	}
	if !managed {
		out["cliMigration"] = "This standalone executable stays pinned. Use scripts/install.sh once and point your shell and MCP host at its launcher."
	}
	if current {
		out["current"] = true
	}
	if notifyErr != nil {
		out["engineNotifyError"] = contracts.APIError{
			Code:    "UPDATE_ENGINE_NOTIFY_FAILED",
			Message: fmt.Sprintf("Runtime %s was published and selected. Engine handover is unconfirmed. Notification failed with %v", installed.Version, notifyErr),
		}
	} else if update != nil {
		out["engineUpdate"] = update
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
	return 0
}
