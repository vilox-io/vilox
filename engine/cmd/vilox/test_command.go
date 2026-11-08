package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	productcli "dev.vilox/engine/internal/cli"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
)

func testCommand(root, socket, workspace string, args []string, output string, timeout time.Duration) int {
	options, err := productcli.ParseTest(args)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 64
	}
	if workspace == "" {
		fmt.Fprintln(os.Stderr, "--workspace is required for test")
		return 64
	}
	if output != "" && len(options.Reporters) == 0 {
		fmt.Fprintln(os.Stderr, "--output requires --reporter")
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
	return executeTestSession(ctx, c, workspace, options, output, os.Stdout, os.Stderr, func(ctx context.Context, runID string) (string, error) {
		return openRuntimeStudio(ctx, root, socket, "debug", workspace, "", runID)
	})
}

func executeTestSession(ctx context.Context, c productcli.Caller, workspace string, options productcli.TestOptions, output string, stdout, stderr io.Writer, openDebug func(context.Context, string) (string, error)) int {
	var watchRoot string
	var err error
	if options.Watch {
		watchRoot, err = productcli.WorkspaceRoot(ctx, c, workspace)
		if err != nil {
			writeCLIError(stderr, err)
			return cliErrorExit(err)
		}
	}
	for {
		before := ""
		if options.Watch {
			before, err = productcli.WatchSnapshot(ctx, watchRoot, output)
			if err != nil {
				writeCLIError(stderr, err)
				return cliErrorExit(err)
			}
		}
		raw, err := productcli.StartTest(ctx, c, workspace, options)
		if err != nil {
			writeCLIError(stderr, err)
			if options.Watch && watchCollectionFailure(err) {
				_ = json.NewEncoder(stderr).Encode(map[string]any{"event": "watch.waiting", "exitCode": cliErrorExit(err)})
				if _, changedErr := productcli.WaitForChange(ctx, watchRoot, output, before); changedErr != nil {
					return cliErrorExit(changedErr)
				}
				continue
			}
			return cliErrorExit(err)
		}
		var started contracts.Run
		if contracts.DecodeJSON(raw, &started) != nil || started.RunID == "" {
			return 70
		}
		if json.NewEncoder(stderr).Encode(map[string]any{"event": "run.started", "run": raw}) != nil {
			return 74
		}
		if options.Debug {
			target, openErr := openDebug(ctx, started.RunID)
			if openErr != nil {
				writeRunWaitError(stderr, raw, openErr)
				return cliErrorExit(openErr)
			}
			_ = json.NewEncoder(stderr).Encode(map[string]any{"event": "debug.opened", "runId": started.RunID, "studioURL": target})
		}
		raw, err = waitForRun(ctx, c, workspace, raw)
		if err != nil {
			writeRunWaitError(stderr, raw, err)
			return cliErrorExit(err)
		}
		var run contracts.Run
		if contracts.DecodeJSON(raw, &run) != nil {
			return 70
		}
		exit, err := runVerdictExit(ctx, c, workspace, run)
		if err != nil {
			writeRunWaitError(stderr, raw, err)
			return cliErrorExit(err)
		}
		if len(options.Reporters) > 0 {
			directory := output
			if directory == "" {
				directory = filepath.Join("test-results", run.RunID)
			} else if options.Watch {
				directory = filepath.Join(directory, run.RunID)
			}
			paths, reportErr := writeTestReporters(ctx, c, workspace, run.RunID, options.Reporters, directory)
			if reportErr != nil {
				writeRunWaitError(stderr, raw, reportErr)
				if ctx.Err() != nil || structuredCallError(reportErr) != nil {
					return cliErrorExit(reportErr)
				}
				return 74
			}
			var result map[string]any
			if contracts.DecodeJSON(raw, &result) != nil {
				return 70
			}
			result["artifacts"] = paths
			if json.NewEncoder(stdout).Encode(result) != nil {
				return 74
			}
		} else {
			fmt.Fprintln(stdout, string(raw))
		}
		if !options.Watch {
			return exit
		}
		_ = json.NewEncoder(stderr).Encode(map[string]any{"event": "watch.waiting", "runId": run.RunID, "exitCode": exit})
		_, err = productcli.WaitForChange(ctx, watchRoot, output, before)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return 130
			}
			writeCLIError(stderr, err)
			return cliErrorExit(err)
		}
	}
}

func watchCollectionFailure(err error) bool {
	var call *client.CallError
	if !errors.As(err, &call) {
		return false
	}
	raw, marshalErr := json.Marshal(call.APIError.Data)
	if marshalErr != nil {
		return false
	}
	var data struct {
		AuthorError *struct {
			Phase string `json:"phase"`
		} `json:"authorError"`
	}
	if contracts.DecodeJSON(raw, &data) != nil || data.AuthorError == nil {
		return false
	}
	return data.AuthorError.Phase == "collect" || data.AuthorError.Phase == "registration"
}
