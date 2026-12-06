package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/runtimecontrol"
)

type projectedOperation struct {
	pluginID  string
	operation string
	namespace string
	action    string
	input     map[string]any
}

type pluginOperationEntry struct {
	ID     string `json:"id"`
	Effect string `json:"effect"`
	CLI    *struct {
		Namespace string `json:"namespace"`
		Action    string `json:"action"`
	} `json:"cli"`
	Input map[string]any `json:"input"`
}

type pluginListEntry struct {
	ID         string                 `json:"id"`
	Enabled    bool                   `json:"enabled"`
	Problem    string                 `json:"problem"`
	Operations []pluginOperationEntry `json:"operations"`
}

// pluginProjection resolves argv against the operations contract of enabled
// plugins. The first namespace word must not collide with a built-in command;
// install-time validation already refuses those, so a collision here means the
// plugin is simply not projected and the command reads as unknown.
func pluginProjection(args []string, plugins []pluginListEntry) *projectedOperation {
	if len(args) == 0 {
		return nil
	}
	for _, plugin := range plugins {
		if !plugin.Enabled || plugin.Problem != "" {
			continue
		}
		for _, operation := range plugin.Operations {
			if operation.CLI == nil || operation.CLI.Namespace == "" || operation.CLI.Action == "" {
				continue
			}
			words := append(strings.Fields(operation.CLI.Namespace), operation.CLI.Action)
			if len(args) < len(words) {
				continue
			}
			match := true
			for i, word := range words {
				if args[i] != word {
					match = false
					break
				}
			}
			if match {
				return &projectedOperation{
					pluginID:  plugin.ID,
					operation: operation.ID,
					namespace: operation.CLI.Namespace,
					action:    operation.CLI.Action,
					input:     operation.Input,
				}
			}
		}
	}
	return nil
}

// pluginProjectionInput parses trailing flags into the operation input object.
// Only --json carries input in this v0: per-key projection requires schemas
// richer than the catalog's flat properties, and inventing a second syntax
// here would fork the flag grammar.
func pluginProjectionInput(projection *projectedOperation, args []string, consumed int) (map[string]any, error) {
	rest := args[consumed:]
	if len(rest) == 0 {
		return map[string]any{}, nil
	}
	if len(rest) == 2 && rest[0] == "--json" {
		return jsonArgument(rest[1])
	}
	if len(rest) == 1 && strings.HasPrefix(rest[0], "--json=") {
		return jsonArgument(rest[0][len("--json="):])
	}
	return nil, fmt.Errorf("INVALID_REQUEST: unknown arguments for %s %s: %s; use --json '<object>'", projection.namespace, projection.action, strings.Join(rest, " "))
}

func pluginProjectionCommand(ctx context.Context, c *client.Client, workspace string, args []string) int {
	body, err := c.Call(ctx, "plugin.list", "", map[string]any{})
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	var plugins []pluginListEntry
	if err := json.Unmarshal(body, &plugins); err != nil {
		writeCLIError(os.Stderr, errors.New("STUDIO_RESPONSE_INVALID: plugin.list did not decode"))
		return 69
	}
	projection := pluginProjection(args, plugins)
	if projection == nil {
		writeCLIError(os.Stderr, errors.New("INVALID_REQUEST: Unknown command; use vilox help"))
		return 64
	}
	consumed := len(strings.Fields(projection.namespace)) + 1
	input, err := pluginProjectionInput(projection, args, consumed)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 64
	}
	result, err := c.Call(ctx, "plugin.invoke", workspace, map[string]any{
		"pluginId":  projection.pluginID,
		"operation": projection.operation,
		"input":     input,
	})
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	fmt.Println(string(result))
	return 0
}

// pluginProjectionHelp renders the dynamic operations discovered from
// plugin.list so vilox help can advertise them alongside built-in commands.
func pluginProjectionHelpLines(query string) []string {
	lines := []string{}
	plugins, err := pluginListBestEffort()
	if err != nil {
		return lines
	}
	for _, plugin := range plugins {
		if !plugin.Enabled || plugin.Problem != "" {
			continue
		}
		for _, operation := range plugin.Operations {
			if operation.CLI == nil || operation.CLI.Namespace == "" || operation.CLI.Action == "" {
				continue
			}
			command := operation.CLI.Namespace + " " + operation.CLI.Action
			if query != "" && !strings.HasPrefix(command, query) {
				continue
			}
			lines = append(lines, fmt.Sprintf("vilox %s\n  %s (%s operation, plugin %s).\n", command, operation.ID, operation.Effect, plugin.ID))
		}
	}
	return lines
}

func pluginListBestEffort() ([]pluginListEntry, error) {
	root := client.DefaultRoot()
	socket := client.Socket(root)
	launch, err := runtimecontrol.NewLaunch(root, socket)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	c, err := runtimecontrol.Connect(ctx, launch, false)
	if err != nil {
		return nil, err
	}
	defer c.HTTP.CloseIdleConnections()
	body, err := c.Call(ctx, "plugin.list", "", map[string]any{})
	if err != nil {
		return nil, err
	}
	var plugins []pluginListEntry
	if err := json.Unmarshal(body, &plugins); err != nil {
		return nil, err
	}
	return plugins, nil
}
