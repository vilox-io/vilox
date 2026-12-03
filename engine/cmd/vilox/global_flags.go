package main

import "strings"

// Global options can surround the human command. Values of command options and
// arguments after -- (or the executable in exec) remain owned by that command.
func globalFlags(args []string) (global, command []string) {
	values := map[string]bool{"state": true, "socket": true, "workspace": true, "output": true, "timeout": true}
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
			commandJSON := assigned || i+1 < len(args) && (strings.HasPrefix(args[i+1], "{") || strings.HasPrefix(args[i+1], "@"))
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
			if values[name] && !assigned && i+1 < len(args) {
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
		if isOption && !assigned && name != "drain" && name != "wait" && name != "if-needed" && name != "h" && name != "help" && name != "allow-flaky" && name != "watch" && name != "debug" && i+1 < len(args) {
			i++
			command = append(command, args[i])
		}
	}
	return global, command
}
