package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"golang.org/x/term"
)

var camelBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)

func parameterFlag(key string, schema map[string]any) string {
	if flag, ok := schema["x-cli-flag"].(string); ok {
		return flag
	}
	return strings.ToLower(camelBoundary.ReplaceAllString(key, "${1}-${2}"))
}

// Device and App selectors use the same two spellings throughout the CLI.
// Other flags keep their declared name.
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

func catalogHasCLIQuery(query string) bool {
	for _, info := range contracts.Methods {
		if info.CLI != "" && (info.CLI == query || strings.HasPrefix(info.CLI, query+" ")) {
			return true
		}
	}
	return false
}

func catalogInvocation(args []string) (string, map[string]any, error) {
	method, count := catalogMethod(args)
	if method == "" {
		return "", nil, nil
	}
	params := map[string]any{}
	schema := commandParameterSchema(method)
	props, _ := schema["properties"].(map[string]any)
	for index := count; index < len(args); index++ {
		flag := args[index]
		if flag == "--params" || flag == "--params-file" {
			if index != count || index+2 != len(args) {
				return method, nil, errors.New("--params and --params-file cannot be mixed with each other or named flags")
			}
			var input io.Reader = strings.NewReader(args[index+1])
			if flag == "--params-file" {
				file, err := os.Open(args[index+1])
				if err != nil {
					return method, nil, errors.New("--params-file could not open input")
				}
				defer file.Close()
				input = file
			}
			decoder := json.NewDecoder(input)
			decoder.UseNumber()
			if decoder.Decode(&params) != nil || decoder.Decode(new(any)) != io.EOF || params == nil {
				return method, nil, fmt.Errorf("%s requires one JSON object", flag)
			}
			break
		}
		key := ""
		var definition map[string]any
		for candidate, raw := range props {
			if method == "device.wireless.pair" && candidate == "pairCode" {
				continue
			}
			property := resolveCLIParameter(raw.(map[string]any), schema)
			name := parameterFlag(candidate, property)
			short := selectorFlag(candidate)
			if flag == "--"+name || short != "" && (flag == "--"+short || flag == "--"+short+"-id") {
				key, definition = candidate, property
				break
			}
		}
		if key == "" || index+1 >= len(args) {
			return method, nil, fmt.Errorf("unknown flag or missing value: %s", flag)
		}
		if _, exists := params[key]; exists {
			return method, nil, fmt.Errorf("duplicate flag: %s", flag)
		}
		index++
		if definition["type"] == "string" {
			params[key] = args[index]
		} else {
			var value any
			decoder := json.NewDecoder(strings.NewReader(args[index]))
			decoder.UseNumber()
			if decoder.Decode(&value) != nil || decoder.Decode(new(any)) != io.EOF {
				return method, nil, fmt.Errorf("flag needs a JSON value: %s", flag)
			}
			params[key] = value
		}
	}
	if method == "device.wireless.pair" && params["platform"] == "android" {
		if _, supplied := params["pairCode"]; supplied {
			return method, nil, errors.New("pairing code must be read from the interactive terminal, not command arguments")
		}
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return method, nil, errors.New("Android pairing requires an interactive terminal for the six-digit code; no pairing was dispatched")
		}
		fmt.Fprint(os.Stderr, "Android pairing code (hidden): ")
		code, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return method, nil, errors.New("could not read Android pairing code; no pairing was dispatched")
		}
		params["pairCode"] = string(code)
		clear(code)
	}
	if err := contracts.Validate("method:"+method, params); err != nil {
		return method, nil, errors.New("invalid parameters; use vilox help " + contracts.Methods[method].CLI)
	}
	if method == "device.app.install" {
		path, err := filepath.Abs(params["file"].(string))
		if err != nil {
			return method, nil, err
		}
		params["file"] = path
	}
	return method, params, nil
}

// Help is a projection of the same operation descriptions and schemas served
// by the Engine/MCP. It never connects to the Engine or reads device state.
func catalogHelp(output io.Writer, args []string) int {
	query := strings.Join(args, " ")
	if query != "" {
		if command, ok := mcpCLICommandFor(query); ok {
			fmt.Fprintf(output, "vilox %s --json '<arguments>'  %s\n", command.Command, command.Description)
			fmt.Fprintf(output, "  Arguments are the same object accepted by MCP tool %s. Use --json @file to read the object from a file.\n", command.Tool)
			if !catalogHasCLIQuery(query) {
				return 0
			}
		}
	} else {
		for _, command := range mcpCLICommands() {
			fmt.Fprintf(output, "vilox %s --json '<arguments>'  %s\n", command.Command, command.Description)
		}
		fmt.Fprintln(output, "  Commands that share an existing name (devices, app, workspace, screen, trace, config, recording, explore) use --json directly after the command for the MCP-equivalent tool; their existing subcommands are unchanged.")
	}
	if query == "" || query == "migrate" || query == "migrate gradation-air" {
		fmt.Fprintln(output, "vilox migrate gradation-air FILE.py... --output NEW_DIRECTORY [--platform android|ios|harmony] [--data FINAL_JSON_DIRECTORY]\n  One-time Python 3 AST import to TypeScript. Preserves final JSON bytes and explicit review diagnostics; never runs legacy code. Exit 65 means review is required.")
		if query != "" {
			return 0
		}
	}
	if query == "" || query == "trace" || query == "trace open" {
		fmt.Fprintln(output, "vilox trace open RUN --workspace ID\n  Export and open the actual offline report with its captured evidence.")
	}
	if query == "trace open" {
		return 0
	}
	if query == "" || query == "test" {
		fmt.Fprintln(output, "vilox test [files] --coverage PLATFORM:RUNTIME [--coverage PLATFORM:RUNTIME] [--device ID] [--project NAME] [--shard i/n] [--watch] [--debug] [--source-run RUN] [--reporter junit,html,trace] [--output DIR] [--timeout duration]\n  --coverage explicitly declares generic platform/runtime targets in the fixed coverage denominator (android|ios|harmony:simulator|physical); it does not pin a target to an exact device. --device and project deviceIds supply candidates only and never define coverage. Missing candidates remain waiting_for_devices and can be explicitly assigned with test assign. --project selects a declared vilox.config.ts project; --definition cannot select a project. --source-run records a sealed source run from the same workspace; it does not reuse its ownership or permissions.\n  Collect, freeze and run tests; watch reruns after source/data changes. The run.started JSON event on stderr provides the Run ID and initial coverage/assignment snapshot before waiting; use test status/details to read current state. Reporters publish original sealed verdicts and captured trace evidence. Interruption retains the Run ID and last observed snapshot without cancelling the Engine-owned run.")
		fmt.Fprintln(output, "  vilox test-run --json '<arguments>' is the one-shot MCP-equivalent run tool; this existing test command remains the collection/run/report workflow.")
	}
	if query == "" || query == "inspect" || query == "record" {
		fmt.Fprintln(output, "vilox inspect|record --workspace ID --device ID\n  Open the selected device in Studio for inspection or recording. Device interaction starts only from the explicit Studio controls.")
		if query != "" {
			return 0
		}
	}
	if query == "" || query == "doctor" {
		fmt.Fprintln(output, "vilox doctor [--workspace ID]\n  Check the Engine and connected devices. With a project, also read its Agent preparation records.")
	}
	if query == "doctor" {
		return 0
	}
	names := []string{}
	for method, info := range contracts.Methods {
		if info.CLI != "" && (info.CLI == query || query == "" || strings.HasPrefix(info.CLI, query+" ")) {
			names = append(names, method)
		}
	}
	if len(names) == 0 {
		fmt.Fprintln(output, "Unknown command")
		return 64
	}
	sort.Slice(names, func(i, j int) bool { return contracts.Methods[names[i]].CLI < contracts.Methods[names[j]].CLI })
	for _, method := range names {
		info := contracts.Methods[method]
		fmt.Fprintf(output, "vilox %s\n  %s\n", info.CLI, info.Description)
		if info.CLI != query {
			continue
		}
		if info.Workspace == "required" {
			fmt.Fprintln(output, "  Project context: --workspace ID or VILOX_WORKSPACE.")
		}
		schema := commandParameterSchema(method)
		props, _ := schema["properties"].(map[string]any)
		required := map[string]bool{}
		if keys, ok := schema["required"].([]any); ok {
			for _, key := range keys {
				required[key.(string)] = true
			}
		}
		keys := []string{}
		for key := range props {
			if method == "device.wireless.pair" && key == "pairCode" {
				continue
			}
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			property := resolveCLIParameter(props[key].(map[string]any), schema)
			kind := "optional"
			if required[key] {
				kind = "required"
			}
			valueType := property["type"]
			if valueType == nil {
				valueType = "JSON"
			}
			label := "--" + parameterFlag(key, property)
			if short := selectorFlag(key); short != "" {
				label = "--" + short + ", --" + short + "-id"
			}
			fmt.Fprintf(output, "  %s <%v> (%s)\n", label, valueType, kind)
			if description, ok := property["description"].(string); ok {
				fmt.Fprintf(output, "    %s\n", description)
			}
		}
		if method == "device.wireless.pair" {
			fmt.Fprintln(output, "  For Android, pairing code is read without echo from interactive stdin, never command arguments. --params and --params-file accept platform/target only. iOS pairing uses the discovered CoreDevice target without a code.")
		} else {
			fmt.Fprintln(output, "  --params '{...}' accepts the complete canonical parameter object instead of named flags.")
		}
		fmt.Fprintln(output, "  --params-file <path> reads one canonical JSON object from a file or /dev/fd/N, keeping values out of command arguments. It cannot be mixed with --params or named flags.")
		if method == "network.recording.export" {
			fmt.Fprintln(output, "  --output <new file> (required): preserve the exact complete replay archive; existing files are never overwritten.")
		}
		networkCaptureHelp(output, method)
	}
	return 0
}

func returnsAppOperation(method string) bool {
	switch method {
	case "device.app.install", "device.app.uninstall", "device.app.launch", "device.app.terminate", "device.app.open-url":
		return true
	}
	return false
}

func appOperationExit(method string, result []byte) int {
	if !returnsAppOperation(method) {
		return 0
	}
	var op contracts.AppOperation
	if json.NewDecoder(bytes.NewReader(result)).Decode(&op) != nil || op.OperationID == "" {
		return 70
	}
	if appOperationSucceeded(op) {
		return 0
	}
	if op.State == "rejected_before_effect" || op.State == "settled_error" || op.Resolution == "terminal_error" || op.Resolution == "not_dispatched" {
		return 1
	}
	return 2
}

func appOperationSucceeded(op contracts.AppOperation) bool {
	return op.State == "settled_ok" || op.State == "unknown" && op.Resolution == "terminal_ok" && op.ReceiptID != ""
}
