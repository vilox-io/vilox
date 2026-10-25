package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"golang.org/x/term"
)

// Distribution builds set these from the product manifest and source receipt.
var buildVersion = "1.1.1"
var buildSourceHash = "unversioned"

func main() { os.Exit(run()) }
func run() int {
	f := flag.NewFlagSet("vilox", flag.ContinueOnError)
	root := f.String("state", client.DefaultRoot(), "state root")
	socket := f.String("socket", "", "UDS endpoint")
	workspace := f.String("workspace", os.Getenv("VILOX_WORKSPACE"), "workspace ID (or explicit VILOX_WORKSPACE)")
	output := f.String("output", "", "new report ZIP path (report export only)")
	wait := f.Bool("wait", false, "wait for run start to seal and return its verdict")
	if f.Parse(os.Args[1:]) != nil {
		return 64
	}
	args := f.Args()
	if len(args) == 0 {
		fmt.Println("vilox [--workspace ID] <domain> <operation> [named flags]; use vilox help for the operation catalog")
		fmt.Println("Local commands: engine install|start|recover|status|stop, web open, mcp, exec, version")
		return 0
	}
	if args[0] == "version" {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"version": buildVersion, "sourceTreeSha256": buildSourceHash, "protocolVersion": contracts.ProtocolVersion, "schemaHash": contracts.SchemaHash})
		return 0
	}
	if args[0] == "help" {
		if len(args) == 1 {
			code := catalogHelp(os.Stdout, nil)
			_, extra := pluginHelp(*root, nil)
			if extra != 0 {
				return extra
			}
			return code
		}
		if handled, code := pluginHelp(*root, args[1:]); handled {
			return code
		}
		return catalogHelp(os.Stdout, args[1:])
	}
	if method, _ := catalogMethod(args); method == "plugin.list" || method == "plugin.install" || method == "plugin.enable" || method == "plugin.remove" {
		return pluginCommand(*root, args)
	}
	if method, _ := catalogMethod(args); method == "" && args[0] != "engine" && args[0] != "web" && args[0] != "mcp" && args[0] != "exec" {
		if handled, code := runExtension(*root, args); handled {
			return code
		}
	}
	if *socket == "" {
		*socket = client.Socket(*root)
	}
	if args[0] == "engine" {
		return engineCommand(*root, *socket, args[1:])
	}
	if args[0] == "web" {
		return webCommand(*root, *socket, args[1:])
	}
	if args[0] == "mcp" {
		return mcpCommand(os.Stdin, os.Stdout, *root, *socket, *workspace, args[1:])
	}
	if args[0] == "exec" {
		program, err := parseProgramCommand(*workspace, args[1:])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 64
		}
		c, err := connectEngine(*root, *socket, true)
		if err != nil {
			writeCLIError(os.Stderr, err)
			return 69
		}
		return runProgramCommand(c, *workspace, program)
	}

	method, params, parseErr := catalogInvocation(args)
	if parseErr != nil {
		fmt.Fprintln(os.Stderr, parseErr)
		return 64
	}
	if params == nil {
		params = map[string]any{}
	}
	if method == "" {
		fmt.Fprintln(os.Stderr, "Unknown command; use vilox help")
		return 64
	}
	if *output != "" && method != "report.export" || *wait && method != "run.start" {
		fmt.Fprintln(os.Stderr, "--output requires report export; --wait requires run start")
		return 64
	}
	info, ok := contracts.Methods[method]
	if !ok {
		return 64
	}
	if info.Workspace == "required" && *workspace == "" {
		fmt.Fprintln(os.Stderr, "--workspace is required for this operation")
		return 64
	}
	c, e := connectEngine(*root, *socket, method != "studio.status")
	if e != nil {
		writeCLIError(os.Stderr, e)
		return 69
	}
	if info.Human {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Fprintln(os.Stderr, "This method needs a human in an interactive terminal.")
			return 77
		}
		fmt.Fprint(os.Stderr, "确认 "+method+"？输入 YES: ")
		answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(answer) != "YES" {
			return 3
		}
	}
	result, e := c.Call(context.Background(), method, *workspace, params)
	if e != nil {
		writeCLIError(os.Stderr, e)
		return 69
	}
	if method == "report.export" {
		path, err := downloadReport(c, *workspace, result, *output)
		if err != nil {
			writeCLIError(os.Stderr, err)
			return 74
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"path": path})
		return 0
	}
	if !*wait {
		fmt.Println(string(result))
		return appOperationExit(method, result)
	}
	var r contracts.Run
	if json.Unmarshal(result, &r) != nil {
		return 70
	}
	for {
		result, e = c.Call(context.Background(), "run.status", *workspace, map[string]any{"runId": r.RunID})
		if e != nil {
			writeCLIError(os.Stderr, e)
			return 69
		}
		if json.Unmarshal(result, &r) != nil {
			return 70
		}
		if r.SealedAt != "" {
			fmt.Println(string(result))
			return int(r.Verdict.ExitCode)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
