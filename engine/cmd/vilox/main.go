package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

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
	output := f.String("output", "", "report directory for test, or new file for trace/network recording export")
	_ = f.Bool("json", false, "emit JSON (the default output format)")
	timeout := f.Duration("timeout", 0, "caller deadline for test (0 waits without a deadline)")
	global, args := globalFlags(os.Args[1:])
	if f.Parse(global) != nil {
		return 64
	}
	if len(args) == 0 {
		fmt.Print(`Vilox · 移动 App 验证工作台

设备与 App
  vilox devices --refresh true
  vilox app install --device ID --file app.apk
  vilox doctor

项目回归
  vilox workspace list
  vilox help test

打开工作台   vilox web open
全部命令     vilox help
`)
		return 0
	}
	if args[0] == "migrate" {
		return migrateCommand(args[1:], *output)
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
	if method, _ := catalogMethod(args); method == "" && args[0] != "engine" && args[0] != "web" && args[0] != "mcp" && args[0] != "exec" && args[0] != "test" && args[0] != "doctor" && args[0] != "record" && args[0] != "inspect" && args[0] != "net" {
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
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		c, err := connectEngineContext(ctx, *root, *socket, true)
		if err != nil {
			writeCLIError(os.Stderr, err)
			return cliErrorExit(err)
		}
		return runProgramCommand(ctx, c, *workspace, program)
	}

	if args[0] == "trace" && len(args) > 1 && args[1] == "open" {
		return traceCommand(*root, *socket, *workspace, args[1:], *output, *timeout)
	}

	if args[0] == "test" {
		if method, _ := catalogMethod(args); method == "" {
			if *timeout < 0 {
				fmt.Fprintln(os.Stderr, "test --timeout must be non-negative")
				return 64
			}
			return testCommand(*root, *socket, *workspace, args[1:], *output, *timeout)
		}
	}
	if args[0] == "doctor" {
		if len(args) != 1 || *timeout != 0 || *output != "" {
			return 64
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		c, err := connectEngineContext(ctx, *root, *socket, false)
		if err != nil {
			writeCLIError(os.Stderr, err)
			return cliErrorExit(err)
		}
		defer c.HTTP.CloseIdleConnections()
		return doctorCommand(ctx, c, *workspace, os.Stdout, os.Stderr)
	}
	catalogName, _ := catalogMethod(args)
	if (args[0] == "record" || args[0] == "inspect") && catalogName == "" {
		if *output != "" || *timeout != 0 {
			return 64
		}
		return studioCommand(*root, *socket, *workspace, args[0], args[1:])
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
	timeoutSet := false
	f.Visit(func(option *flag.Flag) {
		if option.Name == "timeout" {
			timeoutSet = true
		}
	})
	if *output != "" && method != "report.export" && method != "network.recording.export" || timeoutSet {
		fmt.Fprintln(os.Stderr, "--output requires test reporters, trace export or net recording export; --timeout requires test")
		return 64
	}
	if method == "network.recording.export" && *output == "" {
		fmt.Fprintln(os.Stderr, "net recording export requires --output NEW_FILE")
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
	if info.Human && !term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprintln(os.Stderr, "This method needs a human in an interactive terminal.")
		return 77
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *timeout)
		defer cancel()
	}
	c, e := connectEngineContext(ctx, *root, *socket, method != "studio.status")
	if e != nil {
		writeCLIError(os.Stderr, e)
		return cliErrorExit(e)
	}
	if info.Human {
		if method == "network.authorize" {
			if err := networkCaptureAuthorization(ctx, c, *workspace, params, os.Stderr); err != nil {
				writeCLIError(os.Stderr, err)
				return cliErrorExit(err)
			}
		}
		fmt.Fprint(os.Stderr, "确认 "+method+"？输入 YES: ")
		// NotifyContext owns the signal while this prompt is active. Closing our
		// stdin unblocks the read when the caller interrupts instead of swallowing it.
		stopRead := context.AfterFunc(ctx, func() { _ = os.Stdin.Close() })
		answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		stopRead()
		if strings.TrimSpace(answer) != "YES" || ctx.Err() != nil {
			return 130
		}
	}
	result, e := c.Call(ctx, method, *workspace, params)
	if e != nil {
		writeCLIError(os.Stderr, e)
		return cliErrorExit(e)
	}
	if method == "network.recording.export" {
		item, err := writeNetworkRecordingExport(result, *workspace, *output)
		if err != nil {
			writeCLIError(os.Stderr, err)
			return 74
		}
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"path": *output, "evidence": item}) != nil {
			return 74
		}
		return 0
	}
	if method == "report.export" {
		path, err := downloadReportContext(ctx, c, *workspace, result, *output)
		if err != nil {
			writeCLIError(os.Stderr, err)
			if ctx.Err() != nil {
				return cliErrorExit(ctx.Err())
			}
			return 74
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"path": path})
		return 0
	}
	fmt.Println(string(result))
	return appOperationExit(method, result)
}
