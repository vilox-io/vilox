package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/processgroup"
)

func pluginCommand(root string, args []string) int {
	m := extensions.Manager{Root: root}
	var result any
	var err error
	method, params, err := catalogInvocation(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 64
	}
	switch method {
	case "plugin.list":
		result, err = m.List()
	case "plugin.install":
		result, err = m.Install(context.Background(), params["source"].(string), append(contracts.CommandNamespaces(), "test", "doctor", "record", "inspect"))
	case "plugin.enable":
		result, err = m.Enable(params["id"].(string), params["enabled"].(bool))
	case "plugin.remove":
		err = m.Remove(params["id"].(string))
		result = map[string]any{"removed": err == nil, "id": params["id"]}
	default:
		return 64
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 69
	}
	if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
		return 74
	}
	return 0
}

func pluginHelp(root string, args []string) (bool, int) {
	all, err := (extensions.Manager{Root: root, Kind: "cli"}).List()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return true, 69
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Command != all[j].Command {
			return all[i].Command < all[j].Command
		}
		return all[i].ID < all[j].ID
	})
	query := ""
	if len(args) > 1 {
		queryArgs := args[1:]
		if queryArgs[0] == "help" || queryArgs[0] == "--help" {
			queryArgs = queryArgs[1:]
		}
		query = strings.Join(queryArgs, " ")
	}
	matched := false
	namespace := ""
	for _, p := range all {
		if len(args) > 0 && args[0] != p.Command {
			continue
		}
		matched = true
		if namespace != p.Command {
			fmt.Printf("vilox %s\n", p.Command)
			namespace = p.Command
		}
		fmt.Printf("  %s (plugin %s %s)\n", p.Description, p.ID, p.Version)
		if p.Problem != "" {
			fmt.Println("  Plugin unavailable: " + p.Problem)
			continue
		}
		if !p.Enabled {
			fmt.Println("  Plugin disabled")
			continue
		}
		for _, c := range p.Commands {
			if query == "" || c.Name == query || strings.HasPrefix(c.Name, query+" ") {
				fmt.Printf("  vilox %s %s\n    %s\n", p.Command, c.Name, c.Description)
			}
		}
	}
	return matched, 0
}

func runExtension(root string, args []string) (bool, int) {
	m := extensions.Manager{Root: root, Kind: "cli"}
	all, err := m.List()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return true, 69
	}
	knownNamespace := false
	for _, plugin := range all {
		if plugin.Command == args[0] {
			knownNamespace = true
			break
		}
	}
	if !knownNamespace {
		return false, 0
	}
	if len(args) == 1 || args[1] == "--help" || args[1] == "help" {
		return pluginHelp(root, args)
	}
	owners, err := extensions.CLICommandOwners(all, args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return true, 69
	}
	p, exists := owners[args[1]]
	if !exists {
		fmt.Fprintf(os.Stderr, "PLUGIN_COMMAND_UNKNOWN: %s %s\n", args[0], args[1])
		return true, 64
	}
	p, release, err := m.Acquire(p.ID, p.Version)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return true, 69
	}
	defer release()
	if !p.Manifest.OwnsCLICommand(args[0], args[1]) {
		fmt.Fprintln(os.Stderr, "PLUGIN_COMMAND_CHANGED")
		return true, 69
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	entry := filepath.Join(p.Directory, p.Entrypoint)
	command, tail := entry, args[1:]
	if p.Runtime != "" {
		command = p.Runtime
		tail = append([]string{entry}, tail...)
	}
	cmd := exec.CommandContext(ctx, command, tail...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "VILOX_STATE="+root, "VILOX_PLUGIN_ROOT="+p.Directory)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return processgroup.Signal(cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	err = cmd.Run()
	if cmd.Process != nil {
		if groupErr := processgroup.Retire(cmd.Process.Pid, cmd.ProcessState); groupErr != nil {
			fmt.Fprintln(os.Stderr, "PLUGIN_PROCESS_GROUP_EXIT_UNCONFIRMED:", groupErr)
			return true, 69
		}
	}
	if ctx.Err() != nil {
		return true, 130
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if exit.ExitCode() < 0 {
				return true, 130
			}
			return true, exit.ExitCode()
		}
		fmt.Fprintln(os.Stderr, err)
		return true, 69
	}
	return true, 0
}
