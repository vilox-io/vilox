package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/envvars"
)

type programCommand struct {
	cwd  string
	args []string
}

func parseProgramCommand(workspace string, args []string) (programCommand, error) {
	f := flag.NewFlagSet("exec", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	cwd := f.String("cwd", "", "program working directory (default: invoking directory)")
	if err := f.Parse(args); err != nil {
		return programCommand{}, err
	}
	if workspace == "" || f.NArg() == 0 {
		return programCommand{}, errors.New("INVALID_REQUEST: Use vilox --workspace ID exec [--cwd DIR] COMMAND [ARG...].")
	}
	directory := *cwd
	if directory == "" {
		var err error
		directory, err = os.Getwd()
		if err != nil {
			return programCommand{}, err
		}
	}
	directory, err := filepath.Abs(directory)
	if err != nil {
		return programCommand{}, err
	}
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		return programCommand{}, errors.New("PROGRAM_DIRECTORY_REQUIRED")
	}
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return programCommand{}, errors.New("PROGRAM_DIRECTORY_REQUIRED")
	}
	return programCommand{cwd: directory, args: f.Args()}, nil
}

func runProgramCommand(ctx context.Context, c *client.Client, workspace string, program programCommand) (code int) {
	if err := checkEngine(ctx, c, "exec"); err != nil {
		writeCLIError(os.Stderr, err)
		return 69
	}
	raw, err := c.Call(ctx, "env.vars.resolve", workspace, map[string]any{})
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	var resolved contracts.EnvVarResolved
	if err := json.Unmarshal(raw, &resolved); err != nil {
		writeCLIError(os.Stderr, errors.New("STUDIO_RESPONSE_INVALID"))
		return 69
	}
	values := resolved.Values
	command := exec.CommandContext(ctx, program.args[0], program.args[1:]...)
	command.Dir = program.cwd
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "VILOX_") {
			command.Env = append(command.Env, value)
		}
	}
	socket := c.RestrictedSocket
	if socket == "" {
		socket = c.Socket
	}
	command.Env = envvars.Merge(envvars.StripInternal(command.Env), values, []string{"VILOX_ENGINE_SOCKET=" + socket, "VILOX_WORKSPACE_ID=" + workspace})
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return cliErrorExit(ctx.Err())
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return exit.ExitCode()
		}
		writeCLIError(os.Stderr, errors.New("PROGRAM_COMMAND_UNAVAILABLE"))
		return 69
	}
	return 0
}
