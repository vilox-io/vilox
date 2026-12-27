package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/internal/client"
)

type projectedAction struct {
	version   string
	pluginID  string
	actionID  string
	namespace string
	action    string
	input     map[string]any
}

type pluginProjectionInvocation struct {
	expectedVersion string
	input           map[string]any
	deviceID        *string
	appID           *string
	confirm         bool
}

type pluginActionEntry struct {
	ID     string `json:"id"`
	Effect string `json:"effect"`
	Guard  string `json:"guard"`
	CLI    *struct {
		Namespace string `json:"namespace"`
		Action    string `json:"action"`
	} `json:"cli"`
	Input map[string]any `json:"input"`
}

type pluginListEntry struct {
	Version string              `json:"version"`
	ID      string              `json:"id"`
	Enabled bool                `json:"enabled"`
	Problem string              `json:"problem"`
	Actions []pluginActionEntry `json:"actions"`
}

// pluginProjection resolves argv against the actions contract of enabled
// plugins. The first namespace word must not collide with a built-in command;
// install-time validation already refuses those, so a collision here means the
// plugin is simply not projected and the command reads as unknown.
func pluginProjection(args []string, plugins []pluginListEntry) *projectedAction {
	if len(args) == 0 {
		return nil
	}
	for _, plugin := range plugins {
		if !plugin.Enabled || plugin.Problem != "" {
			continue
		}
		for _, action := range plugin.Actions {
			if action.CLI == nil || action.CLI.Namespace == "" || action.CLI.Action == "" {
				continue
			}
			words := append(strings.Fields(action.CLI.Namespace), action.CLI.Action)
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
				return &projectedAction{
					version:   plugin.Version,
					pluginID:  plugin.ID,
					actionID:  action.ID,
					namespace: action.CLI.Namespace,
					action:    action.CLI.Action,
					input:     action.Input,
				}
			}
		}
	}
	return nil
}

// parsePluginProjectionInvocation parses trailing flags into the action input,
// top-level device/app selectors, and explicit confirmation. Only --json carries
// business input.
func parsePluginProjectionInvocation(projection *projectedAction, args []string, consumed int) (pluginProjectionInvocation, error) {
	invocation := pluginProjectionInvocation{input: map[string]any{}, expectedVersion: projection.version}
	rest := args[consumed:]
	for index := 0; index < len(rest); index++ {
		flag := rest[index]
		name, _, _ := strings.Cut(flag, "=")
		if name == "--json" {
			input, err := jsonArgument(rest[index:])
			if err != nil {
				return invocation, fmt.Errorf("INVALID_REQUEST: %w", err)
			}
			invocation.input = input
			return invocation, nil
		}
		switch flag {
		case "--expected-version":
			if index+1 >= len(rest) || rest[index+1] == "" || strings.HasPrefix(rest[index+1], "--") {
				return invocation, errors.New("INVALID_REQUEST: --expected-version requires the reviewed plugin version")
			}
			index++
			invocation.expectedVersion = rest[index]
		case "--confirm":
			if index+1 < len(rest) && !strings.HasPrefix(rest[index+1], "--") {
				return invocation, fmt.Errorf("INVALID_REQUEST: --confirm does not take a value for %s %s", projection.namespace, projection.action)
			}
			invocation.confirm = true
		case "--device-id", "--device":
			if index+1 >= len(rest) || strings.HasPrefix(rest[index+1], "--") {
				return invocation, fmt.Errorf("INVALID_REQUEST: %s requires a value for %s %s", flag, projection.namespace, projection.action)
			}
			index++
			value := rest[index]
			invocation.deviceID = &value
		case "--app-id", "--app":
			if index+1 >= len(rest) || strings.HasPrefix(rest[index+1], "--") {
				return invocation, fmt.Errorf("INVALID_REQUEST: %s requires a value for %s %s", flag, projection.namespace, projection.action)
			}
			index++
			value := rest[index]
			invocation.appID = &value
		default:
			if strings.HasPrefix(flag, "--confirm=") {
				return invocation, fmt.Errorf("INVALID_REQUEST: --confirm does not take a value for %s %s", projection.namespace, projection.action)
			}
			return invocation, fmt.Errorf("INVALID_REQUEST: unknown arguments for %s %s: %s; use --device-id, --app-id, --expected-version, --confirm, or --json '<object>'", projection.namespace, projection.action, strings.Join(rest, " "))
		}
	}
	return invocation, nil
}

func (opts cliOptions) pluginProjectionCommand(ctx context.Context, c *client.Client, args []string) int {
	workspace, plugins, err := opts.projectedPlugins(ctx, c)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	projection := pluginProjection(args, plugins)
	if projection == nil {
		writeCLIError(os.Stderr, errors.New("INVALID_REQUEST: Unknown command; use vilox help"))
		return 64
	}
	consumed := len(strings.Fields(projection.namespace)) + 1
	invocation, err := parsePluginProjectionInvocation(projection, args, consumed)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return 64
	}
	params := map[string]any{
		"pluginId": projection.pluginID,
		"action":   projection.actionID,
		"input":    invocation.input,
	}
	if invocation.deviceID != nil {
		params["deviceId"] = *invocation.deviceID
	}
	if invocation.appID != nil {
		params["appId"] = *invocation.appID
	}
	if invocation.expectedVersion != "" {
		params["expectedVersion"] = invocation.expectedVersion
	}
	if invocation.confirm {
		params["confirm"] = true
	}
	result, err := c.Call(ctx, "plugin.invoke", workspace, params)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	fmt.Println(string(result))
	return 0
}

// pluginProjectionHelp renders the dynamic actions discovered from
// plugin.list so vilox help can advertise them alongside built-in commands.
func (opts cliOptions) pluginProjectionHelpLines(query string) []string {
	lines := []string{}
	plugins, err := opts.pluginListBestEffort()
	if err != nil {
		return lines
	}
	for _, plugin := range plugins {
		if !plugin.Enabled || plugin.Problem != "" {
			continue
		}
		for _, action := range plugin.Actions {
			if action.CLI == nil || action.CLI.Namespace == "" || action.CLI.Action == "" {
				continue
			}
			command := action.CLI.Namespace + " " + action.CLI.Action
			if query != "" && !strings.HasPrefix(command, query) {
				continue
			}
			guard := action.Guard
			if guard == "" {
				guard = "none"
			}
			guardHelp := "guard=" + guard
			if guard == "confirm" {
				guardHelp += ", requires --confirm, pin with --expected-version " + plugin.Version
			}
			lines = append(lines, fmt.Sprintf("vilox %s\n  %s (%s action, %s, plugin %s).\n", command, action.ID, action.Effect, guardHelp, plugin.ID))
		}
	}
	return lines
}

func (opts cliOptions) pluginListBestEffort() ([]pluginListEntry, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	c, err := connectEngineContext(ctx, opts.launch, false)
	if err != nil {
		return nil, err
	}
	defer c.HTTP.CloseIdleConnections()
	_, plugins, err := opts.projectedPlugins(ctx, c)
	return plugins, err
}

func (opts cliOptions) projectedPlugins(ctx context.Context, c *client.Client) (string, []pluginListEntry, error) {
	workspace, err := resolveCommandWorkspace(ctx, c, opts.workspace, opts.application, "plugin.list", nil)
	if err != nil {
		return "", nil, err
	}
	body, err := c.Call(ctx, "plugin.list", workspace, map[string]any{})
	if err != nil {
		return "", nil, err
	}
	var plugins []pluginListEntry
	if err := json.Unmarshal(body, &plugins); err != nil {
		return "", nil, errors.New("STUDIO_RESPONSE_INVALID: plugin.list did not decode")
	}
	return workspace, plugins, nil
}
