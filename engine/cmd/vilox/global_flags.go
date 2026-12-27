package main

import (
	"flag"
	"io"
	"os"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
)

type cliOptions struct {
	launch                 runtimecontrol.Launch
	workspace, application string
}

func parseOptions(argv []string) (cliOptions, []string, error) {
	var opts cliOptions
	var state, socket string
	var stateExplicit bool
	f := flag.NewFlagSet("vilox", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&state, "state", client.DefaultRoot(), "state root")
	f.StringVar(&socket, "socket", "", "UDS endpoint")
	f.StringVar(&opts.workspace, "workspace", os.Getenv("VILOX_WORKSPACE"), "workspace ID")
	f.StringVar(&opts.application, "application", "", "application appId, name, or package ID")
	f.Bool("json", false, "emit JSON (the default output format)")
	global, args := globalFlags(argv)
	if err := f.Parse(global); err != nil {
		return opts, nil, err
	}
	workspaceExplicit := false
	f.Visit(func(set *flag.Flag) {
		switch set.Name {
		case "workspace":
			workspaceExplicit = true
		case "state":
			stateExplicit = true
		}
	})
	if strings.TrimSpace(opts.application) != "" && !workspaceExplicit {
		opts.workspace = ""
	}
	launch, err := runtimecontrol.NewLaunch(state, socket, stateExplicit)
	opts.launch = launch
	return opts, args, err
}

// Global options can surround the human command. Values of command options and
// arguments after -- (or the executable in exec) remain owned by that command.
func globalFlags(args []string) (global, command []string) {
	values := map[string]bool{"state": true, "socket": true, "workspace": true, "application": true}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			command = append(command, args[i:]...)
			break
		}
		name, _, assigned := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		isOption := strings.HasPrefix(arg, "-")
		// Existing commands treat --json as a global output switch. A following
		// JSON object or @file makes it the MCP-equivalent command argument.
		if isOption && name == "json" {
			commandJSON := assigned || i+1 < len(args) && (strings.HasPrefix(strings.TrimSpace(args[i+1]), "{") || strings.HasPrefix(args[i+1], "@"))
			if commandJSON {
				command = append(command, arg)
				if !assigned {
					i++
					command = append(command, args[i])
				}
				continue
			}
			global = append(global, arg)
			continue
		}
		if isOption && values[name] {
			global = append(global, arg)
			if !assigned && i+1 < len(args) {
				i++
				global = append(global, args[i])
			}
			continue
		}
		if len(command) > 0 && command[0] == "exec" && !isOption {
			command = append(command, args[i:]...)
			break
		}
		command = append(command, arg)
		// Catalog options all carry values; local engine booleans do not.
		if isOption && !assigned && name != "confirm" && name != "drain" && name != "wait" && name != "if-needed" && name != "h" && name != "help" && i+1 < len(args) {
			i++
			command = append(command, args[i])
		}
	}
	return global, command
}
