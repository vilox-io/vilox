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
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type programCommand struct {
	scopes []string
	cwd    string
	args   []string
}

func parseProgramCommand(workspace string, args []string) (programCommand, error) {
	f := flag.NewFlagSet("exec", flag.ContinueOnError)
	scopesJSON := f.String("scopes", "[]", "requested domains as a JSON array: view, device, network, run (default: read-only)")
	cwd := f.String("cwd", "", "program working directory (default: invoking directory)")
	if err := f.Parse(args); err != nil {
		return programCommand{}, err
	}
	if workspace == "" || f.NArg() == 0 {
		return programCommand{}, errors.New("Use vilox --workspace ID exec [--scopes JSON] [--cwd DIR] COMMAND [ARG...].")
	}
	var scopes []string
	if err := json.Unmarshal([]byte(*scopesJSON), &scopes); err != nil || scopes == nil {
		return programCommand{}, errors.New("PROGRAM_SCOPES_MUST_BE_JSON_ARRAY")
	}
	if err := contracts.Validate("method:auth.delegateProgram", map[string]any{"scopes": scopes}); err != nil {
		return programCommand{}, errors.New("PROGRAM_SCOPE_INVALID")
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
	return programCommand{scopes: scopes, cwd: directory, args: f.Args()}, nil
}

func runProgramCommand(c *client.Client, workspace string, program programCommand) (code int) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	body, err := c.Call(ctx, "studio.status", "", map[string]any{})
	var status struct{ ProtocolVersion, SchemaHash string }
	if err != nil || json.Unmarshal(body, &status) != nil || status.ProtocolVersion != contracts.ProtocolVersion || status.SchemaHash != contracts.SchemaHash {
		if err != nil {
			writeCLIError(os.Stderr, err)
		} else {
			fmt.Fprintln(os.Stderr, "ENGINE_HANDSHAKE_FAILED")
		}
		return 69
	}
	body, err = c.Call(ctx, "auth.delegateProgram", workspace, map[string]any{"scopes": program.scopes})
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 69
	}
	var grant struct {
		PrincipalID, Token, WorkspaceID string
		Scopes                          []string
	}
	if json.Unmarshal(body, &grant) != nil || grant.PrincipalID == "" || grant.Token == "" || grant.WorkspaceID != workspace || len(grant.Scopes) == 0 {
		fmt.Fprintln(os.Stderr, "PROGRAM_CREDENTIAL_INVALID")
		return 70
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if _, err := c.Call(cleanup, "auth.revokeProgram", workspace, map[string]any{"principalId": grant.PrincipalID}); err != nil {
			writeCLIError(os.Stderr, err)
			if code == 0 {
				code = 70
			}
		}
	}()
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
	scopes, _ := json.Marshal(grant.Scopes)
	command.Env = append(command.Env, "VILOX_ENGINE_SOCKET="+socket, "VILOX_ENGINE_TOKEN="+grant.Token, "VILOX_WORKSPACE_ID="+workspace, "VILOX_ENGINE_SCOPES="+string(scopes))
	if err := command.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return exit.ExitCode()
		}
		if ctx.Err() != nil {
			return 130
		}
		fmt.Fprintln(os.Stderr, "PROGRAM_COMMAND_UNAVAILABLE")
		return 69
	}
	return 0
}
