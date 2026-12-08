package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
	"github.com/vilox-io/vilox/engine/internal/selfupdate"
)

// vilox update runs the update chain in the local CLI process: check the feed,
// download, verify, stage and publish through runtimecontrol.Install — then,
// and only then, nudge the Engine over the operator socket. The Engine never
// downloads or replaces its own payload bytes.
func updateCommand(root, socket string, args []string) int {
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
	staging := ""
	if source == "" {
		release, latestErr := selfupdate.Latest(budget)
		if latestErr != nil {
			writeCLIError(os.Stderr, latestErr)
			return cliErrorExit(latestErr)
		}
		var active runtimecontrol.Installed
		if readErr := paths.Read("active", &active); readErr == nil && !selfupdate.Newer(release.Version, active.Version) {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"installed": active,
				"current":   true,
				"restarted": false,
			})
			return 0
		}
		staged, stageErr := selfupdate.Stage(budget, release, filepath.Join(paths.Root, "versions"))
		if stageErr != nil {
			writeCLIError(os.Stderr, stageErr)
			return cliErrorExit(stageErr)
		}
		source = staged
		staging = filepath.Dir(staged)
		defer os.RemoveAll(staging)
	}
	// InstallUpdate publishes beside a running Engine: the versions/ tree is
	// immutable under a live process, and whether the Engine restarts into the
	// new build is the update state machine's call, never the installer's.
	installed, err := paths.InstallUpdate(budget, source)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	out := map[string]any{
		"installed": installed,
		"restarted": false,
	}
	// The nudge is best-effort in one direction only: a running Engine is told
	// to re-read the published payload; a stopped Engine simply starts into
	// the new version next time. Install already refused a live Engine running
	// a different build, so reaching here means the publish is final.
	if socket == "" {
		socket = client.Socket(root)
	}
	launch, launchErr := runtimecontrol.NewLaunch(root, socket)
	if launchErr == nil {
		ctx, cancel := context.WithTimeout(operation, 10*time.Second)
		defer cancel()
		if c, connectErr := runtimecontrol.Connect(ctx, launch, false); connectErr == nil {
			body, callErr := c.Call(ctx, "engine.update", "", map[string]any{})
			c.HTTP.CloseIdleConnections()
			if callErr == nil {
				var update map[string]any
				if json.Unmarshal(body, &update) == nil {
					out["engineUpdate"] = update
				}
			}
		}
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
	return 0
}
