package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

var camelBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)

func parameterFlag(key string, schema map[string]any) string {
	if flag, ok := schema["x-cli-flag"].(string); ok {
		return flag
	}
	return strings.ToLower(camelBoundary.ReplaceAllString(key, "${1}-${2}"))
}

func selectorFlag(key string) string {
	switch key {
	case "deviceId":
		return "device"
	case "appId":
		return "app"
	}
	return ""
}

func catalogMethod(args []string) (string, int) {
	best, count := "", 0
	for method, info := range contracts.Methods {
		if info.CLI == "" {
			continue
		}
		parts := strings.Fields(info.CLI)
		if len(args) >= len(parts) && strings.Join(args[:len(parts)], " ") == info.CLI {
			if len(parts) > count {
				best, count = method, len(parts)
			}
		}
	}
	return best, count
}

func jsonArgument(raw string) (map[string]any, error) {
	body := []byte(raw)
	if strings.HasPrefix(raw, "@") {
		path := strings.TrimPrefix(raw, "@")
		if path == "" {
			return nil, errors.New("@file requires a path")
		}
		var err error
		body, err = os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("--json could not read %s", path)
		}
	}
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	var params map[string]any
	if decoder.Decode(&params) != nil || decoder.Decode(new(any)) != io.EOF || params == nil {
		return nil, errors.New("--json requires exactly one JSON object")
	}
	return params, nil
}

func flagValue(flag string, definition map[string]any, raw string) (any, error) {
	switch kind := definition["type"].(type) {
	case string:
		switch kind {
		case "string":
			return raw, nil
		case "boolean":
			switch raw {
			case "true":
				return true, nil
			case "false":
				return false, nil
			}
			return nil, fmt.Errorf("flag needs true or false: %s", flag)
		case "integer":
			value, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("flag needs an integer value: %s", flag)
			}
			return value, nil
		case "number":
			value, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				return nil, fmt.Errorf("flag needs a number value: %s", flag)
			}
			return value, nil
		}
	case []any:
		for _, item := range kind {
			if item == "string" {
				if raw == "null" {
					return nil, nil
				}
				return raw, nil
			}
		}
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("flag needs a JSON value: %s", flag)
	}
	return value, nil
}

func catalogInvocation(args []string) (string, map[string]any, error) {
	method, count := catalogMethod(args)
	if method == "" {
		return "", nil, nil
	}
	schema := commandParameterSchema(method)
	params := map[string]any{}
	for index := count; index < len(args); index++ {
		flag := args[index]
		if flag == "--json" || flag == "--params" {
			if index+1 != len(args)-1 {
				return method, nil, errors.New("--json must be the final argument")
			}
			params, err := jsonArgument(args[index+1])
			if err != nil {
				return method, nil, err
			}
			if err := contracts.Validate("method:"+method, params); err != nil {
				return method, nil, errors.New("invalid parameters; use vilox help " + contracts.Methods[method].CLI)
			}
			return method, params, nil
		}
		if strings.HasPrefix(flag, "--json=") || strings.HasPrefix(flag, "--params=") {
			if index+1 != len(args) {
				return method, nil, errors.New("--json must be the final argument")
			}
			raw := flag[strings.IndexByte(flag, '=')+1:]
			params, err := jsonArgument(raw)
			if err != nil {
				return method, nil, err
			}
			if err := contracts.Validate("method:"+method, params); err != nil {
				return method, nil, errors.New("invalid parameters; use vilox help " + contracts.Methods[method].CLI)
			}
			return method, params, nil
		}
		if !strings.HasPrefix(flag, "--") || index+1 >= len(args) {
			return method, nil, fmt.Errorf("unknown flag or missing value: %s", flag)
		}
		props, _ := schema["properties"].(map[string]any)
		key, definition := "", map[string]any{}
		for candidate, raw := range props {
			property := resolveCLIParameter(raw.(map[string]any), schema)
			name := parameterFlag(candidate, property)
			short := selectorFlag(candidate)
			if flag == "--"+name || short != "" && (flag == "--"+short || flag == "--"+short+"-id") {
				key, definition = candidate, property
				break
			}
		}
		if key == "" {
			return method, nil, fmt.Errorf("unknown flag: %s; use --json '<object>'", flag)
		}
		index++
		value, err := flagValue(flag, definition, args[index])
		if err != nil {
			return method, nil, err
		}
		params[key] = value
	}
	if err := contracts.Validate("method:"+method, params); err != nil {
		return method, nil, errors.New("invalid parameters; use vilox help " + contracts.Methods[method].CLI)
	}
	return method, params, nil
}

func catalogHelp(output io.Writer, args []string) error {
	query := strings.Join(args, " ")
	if query != "" {
		if command, _ := catalogMethod(args); command != "" {
			info := contracts.Methods[command]
			fmt.Fprintf(output, "vilox %s\n  %s\n", info.CLI, methodDescription(command))
			if methodRequiresWorkspace(command) {
				fmt.Fprintln(output, "  Workspace-scoped: pass --application (logical appId, name, or package ID) or --workspace; a sole accessible workspace is selected automatically.")
				if methodUsesCasePaths(command) {
					fmt.Fprintln(output, "  Declared case paths are used to infer the workspace when possible.")
				}
			} else {
				switch command {
				case "run.list", "case.list", "agent.list", "agent.history":
					fmt.Fprintln(output, "  Without an application or workspace selector, reads across all accessible applications.")
				}
			}
			schema := commandParameterSchema(command)
			props, _ := schema["properties"].(map[string]any)
			required := map[string]bool{}
			if keys, ok := schema["required"].([]any); ok {
				for _, key := range keys {
					required[key.(string)] = true
				}
			}
			keys := make([]string, 0, len(props))
			for key := range props {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				property := resolveCLIParameter(props[key].(map[string]any), schema)
				kind := "optional"
				if required[key] {
					kind = "required"
				}
				label := "--" + parameterFlag(key, property)
				if short := selectorFlag(key); short != "" {
					label = "--" + short + ", --" + short + "-id"
				}
				typeText := fmt.Sprintf("%v", property["type"])
				switch declared := property["type"].(type) {
				case string:
					typeText = declared
				case []any:
					for _, value := range declared {
						if name, ok := value.(string); ok {
							typeText = name
							break
						}
					}
				}
				if typeText == "array" {
					typeText = "JSON array"
				}
				line := fmt.Sprintf("  %s <%s> (%s)", label, typeText, kind)
				if description, _ := property["description"].(string); description != "" {
					line += "  " + description
				}
				if command == "lab.install" && key == "platforms" {
					line += "  Example: --platforms '[\"android\",\"ios\"]'"
				}
				fmt.Fprintln(output, line)
			}
			if command == "run.start" {
				fmt.Fprintln(output, "  --wait  wait until the run reaches a terminal status")
			}
			fmt.Fprintln(output, "  --json '{...}' accepts the complete parameter object.")
			return nil
		}
	}
	names := make([]string, 0, len(contracts.Methods))
	for method, info := range contracts.Methods {
		if info.CLI != "" && (query == "" || strings.HasPrefix(info.CLI, query)) {
			names = append(names, method)
		}
	}
	sort.Slice(names, func(i, j int) bool { return contracts.Methods[names[i]].CLI < contracts.Methods[names[j]].CLI })
	for _, method := range names {
		info := contracts.Methods[method]
		fmt.Fprintf(output, "vilox %s\n  %s\n", info.CLI, methodDescription(method))
	}
	local := localCommandHelp(output, query)
	var pluginLines []string
	if query == "" || len(names) == 0 && !local {
		pluginLines = pluginProjectionHelpLines(query)
	}
	if len(names) == 0 && !local && len(pluginLines) == 0 {
		return errors.New("INVALID_REQUEST: Unknown command; use vilox help")
	}
	// Plugin actions appear only when an Engine already answers plugin.list;
	// help never starts one just to decorate itself.
	for _, line := range pluginLines {
		fmt.Fprint(output, line)
	}
	if query == "" {
		fmt.Fprintln(output, "Applications: pass --application APP_ID_OR_NAME_OR_PACKAGE; workspace-scoped commands also accept --workspace.")
		fmt.Fprintln(output, "vilox help <resource> <action>")
	}
	return nil
}

// methodDescription keeps the catalog's stable contract text, except where
// the CLI surface must distinguish a local command from its RPC twin.
func methodDescription(method string) string {
	if method == "engine.update" {
		return "Nudge the Engine to evaluate an already-published payload; it does not check or download the feed. Use vilox update for the local feed/download/verify/publish chain."
	}
	return contracts.Methods[method].Description
}

// localCommandHelp describes commands that own the local CLI or state
// directory and therefore have no contract method.
func localCommandHelp(output io.Writer, query string) bool {
	entries := []struct{ name, text string }{
		{"engine install", "vilox engine install --runtime DIR\n  Publish a verified payload directory into the local runtime state. Runs locally; use vilox update for download/verify/publish.\n"},
		{"engine start", "vilox engine start [--runtime DIR] [--if-needed]\n  Escape hatch: start or reuse the Engine when automatic launch cannot recover it.\n"},
		{"engine stop", "vilox engine stop [--drain] [--wait]\n  Escape hatch: stop the Engine explicitly; automatic launch leaves the stop in place.\n"},
		{"service", "vilox service install | uninstall | status\n  Manage the login-resident Engine service (launchd). Runs locally; never contacts the Engine.\n"},
		{"update", "vilox update [--runtime DIR]\n  Download, verify, stage and publish a payload locally, then nudge a running Engine to hand over. This is the only CLI command that downloads updates; vilox engine update is a nudge-only RPC.\n"},
		{"device sign-setup", "vilox device sign-setup --platform harmony [--bundle dev.vilox.mobile] [--udid HEX64 ...] [--no-discover]\n  Acquire HarmonyOS debug signing material automatically: one browser login to the operator's own Huawei developer account, then unattended keystore, certificate, device registration and profile issuance. Writes ~/.vilox/device-signing.json. Runs locally; never contacts the Engine.\n"},
		{"test", "vilox test ...\n  Alias of vilox run: vilox test start --json '{...}' equals vilox run start --json '{...}'.\n"},
		{"status", "vilox status [--platform android|ios|harmony] [--fix]\n  Check local tools, Engine, devices and the Mac system proxy; --platform limits tool checks and device reporting to one platform; --fix installs missing tools in scope: adb, hdc, the managed Go toolchain and Xcode Command Line Tools. Prints JSON.\n"},
		{"doctor", "vilox status [--platform android|ios|harmony] [--fix]\n  Alias for vilox status.\n"},
		{"init", "vilox init [dir]\n  Create vilox.config.ts and cases/example.vilox.ts, then register the application.\n"},
		{"web open", "vilox web open\n  Open the Studio UI in the browser.\n"},
		{"mcp", "vilox mcp\n  Serve the MCP protocol over stdio. Pass application or workspaceId per tool call; startup selectors are not reused.\n"},
		{"exec", "vilox exec [--cwd DIR] COMMAND [ARG...]\n  Run a program with the Engine socket in its environment. Pass --application or --workspace; a sole accessible workspace is used automatically.\n"},
	}
	matched := false
	for _, entry := range entries {
		if query == "" || strings.HasPrefix(entry.name, query) {
			fmt.Fprint(output, entry.text)
			matched = true
		}
	}
	return matched
}
