package main

import (
	"context"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func runWrightCommand(c *client.Client, workspace string, args []string) (code int) {
	if workspace == "" || len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Use vilox --workspace ID exec COMMAND [ARG...].")
		return 64
	}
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
	body, err = c.Call(ctx, "auth.delegateWright", workspace, map[string]any{})
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 69
	}
	var grant struct{ PrincipalID, Token, WorkspaceID, Root string }
	if json.Unmarshal(body, &grant) != nil || grant.PrincipalID == "" || grant.Token == "" || grant.WorkspaceID != workspace || grant.Root == "" {
		fmt.Fprintln(os.Stderr, "WRIGHT_CREDENTIAL_INVALID")
		return 70
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if _, err := c.Call(cleanup, "auth.revokeWright", workspace, map[string]any{"principalId": grant.PrincipalID}); err != nil {
			writeCLIError(os.Stderr, err)
			if code == 0 {
				code = 70
			}
		}
	}()
	command := exec.CommandContext(ctx, args[0], args[1:]...)
	command.Dir = grant.Root
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "VILOX_") {
			command.Env = append(command.Env, value)
		}
	}
	command.Env = append(command.Env, "VILOX_ENGINE_SOCKET="+c.Socket, "VILOX_ENGINE_TOKEN="+grant.Token, "VILOX_WORKSPACE_ID="+workspace)
	if err := command.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return exit.ExitCode()
		}
		if ctx.Err() != nil {
			return 130
		}
		fmt.Fprintln(os.Stderr, "WRIGHT_COMMAND_UNAVAILABLE")
		return 69
	}
	return 0
}
