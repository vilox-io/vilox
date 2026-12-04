package main

import (
	"context"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type programCommand struct {
	cwd  string
	args []string
}

func parseProgramCommand(workspace string, args []string) (programCommand, error) {
	f := flag.NewFlagSet("exec", flag.ContinueOnError)
	cwd := f.String("cwd", "", "program working directory (default: invoking directory)")
	if err := f.Parse(args); err != nil {
		return programCommand{}, err
	}
	if workspace == "" || f.NArg() == 0 {
		return programCommand{}, errors.New("Use vilox --workspace ID exec [--cwd DIR] COMMAND [ARG...].")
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
	body, err := c.Call(ctx, "engine.status", "", map[string]any{})
	var status struct{ ProtocolVersion, SchemaHash string }
	if err != nil || json.Unmarshal(body, &status) != nil || status.ProtocolVersion != contracts.ProtocolVersion || status.SchemaHash != contracts.SchemaHash {
		if err != nil {
			writeCLIError(os.Stderr, err)
		} else {
			fmt.Fprintln(os.Stderr, "ENGINE_HANDSHAKE_FAILED")
		}
		if err != nil {
			return cliErrorExit(err)
		}
		return 69
	}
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
	command.Env = append(command.Env, "VILOX_ENGINE_SOCKET="+socket, "VILOX_WORKSPACE_ID="+workspace)
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return cliErrorExit(ctx.Err())
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return exit.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "PROGRAM_COMMAND_UNAVAILABLE")
		return 69
	}
	return 0
}
