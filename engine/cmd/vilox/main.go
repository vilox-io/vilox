package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/client"
)

var buildVersion = "0.4.0"

func main() { os.Exit(run()) }

func stageRunArchive(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("INVALID_REQUEST: run import requires a regular file")
	}
	source, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer source.Close()
	staged, err := os.CreateTemp("", "vilox-import-*.vilox.zip")
	if err != nil {
		return "", err
	}
	_, copyErr := io.Copy(staged, source)
	if err := errors.Join(copyErr, staged.Close()); err != nil {
		os.Remove(staged.Name())
		return "", err
	}
	return staged.Name(), nil
}

func takeWait(args []string) ([]string, bool) {
	out := make([]string, 0, len(args))
	wait := false
	for _, arg := range args {
		if arg == "--wait" {
			wait = true
			continue
		}
		out = append(out, arg)
	}
	return out, wait
}

func takeHelp(args []string) ([]string, bool) {
	out := make([]string, 0, len(args))
	help := false
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			help = true
			continue
		}
		out = append(out, arg)
	}
	return out, help
}

func helpCommand(args []string) int {
	if pluginAuthorHelpCommand(os.Stdout, args) {
		return 0
	}
	if err := catalogHelp(os.Stdout, args); err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	pluginAuthorHelpAppendix(os.Stdout, args)
	return 0
}

func run() int {
	managed, err := followManagedCLI()
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	f := flag.NewFlagSet("vilox", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	root := f.String("state", client.DefaultRoot(), "state root")
	socket := f.String("socket", "", "UDS endpoint")
	workspace := f.String("workspace", os.Getenv("VILOX_WORKSPACE"), "workspace ID (or explicit VILOX_WORKSPACE)")
	application := f.String("application", "", "application appId, name, or package ID")
	_ = f.Bool("json", false, "emit JSON (the default output format)")
	global, args := globalFlags(os.Args[1:])
	if err := f.Parse(global); err != nil {
		writeCLIError(os.Stderr, errors.New("INVALID_REQUEST: "+err.Error()))
		return 64
	}
	workspaceExplicit := false
	f.Visit(func(set *flag.Flag) {
		if set.Name == "workspace" {
			workspaceExplicit = true
		}
	})
	commandWorkspace := *workspace
	if strings.TrimSpace(*application) != "" && !workspaceExplicit {
		commandWorkspace = ""
	}
	if len(args) == 0 {
		fmt.Print(`Vilox · mobile App verification workbench

  vilox device list
  vilox run start --json '{"cases":["cases/home.vilox.ts"],"deviceIds":["..."]}'
  vilox help
  vilox mcp
`)
		return 0
	}
	if args[0] == "version" {
		return versionCommand(*root, *socket)
	}
	if args[0] == "help" {
		if len(args) == 1 {
			return helpCommand(nil)
		}
		return helpCommand(args[1:])
	}
	if args[0] == "mcp" {
		if *socket == "" {
			*socket = client.Socket(*root)
		}
		return mcpCommand(os.Stdin, os.Stdout, *root, *socket, args[1:])
	}
	if args[0] == "web" {
		if *socket == "" {
			*socket = client.Socket(*root)
		}
		return webCommand(*root, *socket, args[1:])
	}
	if args[0] == "status" || args[0] == "doctor" {
		return statusCommand(*root, *socket, args[1:])
	}
	// device sign-setup is a local desktop-interactive command: it drives a
	// browser OAuth round and writes ~/.vilox/device-signing.json. Routing it
	// through the Engine RPC would make a remote Engine open a browser on the
	// wrong machine.
	if args[0] == "device" && len(args) > 1 && args[1] == "sign-setup" {
		helpRequested := false
		for _, arg := range args[2:] {
			if arg == "--help" || arg == "-h" {
				helpRequested = true
				break
			}
		}
		if !helpRequested {
			return signSetupCommand(*root, args[2:])
		}
	}
	if args[0] == "init" {
		return initCommand(*root, *socket, args[1:])
	}
	if args[0] == "plugin" && len(args) > 1 && pluginAuthorSubcommand(args[1]) {
		return pluginAuthorCommand(*root, args[1:])
	}
	if args[0] == "exec" {
		program, err := parseProgramCommand(args[1:])
		if err != nil {
			writeCLIError(os.Stderr, err)
			return 64
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		c, err := connectEngineContext(ctx, *root, *socket, true)
		if err != nil {
			writeCLIError(os.Stderr, err)
			return cliErrorExit(err)
		}
		if err := checkEngine(ctx, c, "exec"); err != nil {
			writeCLIError(os.Stderr, err)
			return cliErrorExit(err)
		}
		resolvedWorkspace, err := resolveCommandWorkspace(ctx, c, commandWorkspace, *application, "exec", nil)
		if err != nil {
			writeCLIError(os.Stderr, err)
			return cliErrorExit(err)
		}
		return runProgramCommand(ctx, c, resolvedWorkspace, program)
	}
	// Engine lifecycle commands read or own the state directory itself. They
	// must not fall through to the RPC path, which auto-starts an Engine.
	if args[0] == "engine" {
		if method, _ := catalogMethod(args); len(args) == 1 || localEngineCommand(args[1]) || method == "" {
			return engineCommand(*root, *socket, args[1:])
		}
	}
	// vilox test is the run alias: rewrite argv before catalog projection so
	// every downstream mechanism (flags, --json, --wait) applies unchanged.
	if args[0] == "test" {
		if len(args) == 1 {
			return helpCommand([]string{"test"})
		}
		if args[1] == "--help" || args[1] == "-h" {
			// Leave the help flag in place so the alias's own help is shown.
		} else {
			args = append([]string{"run"}, args[1:]...)
		}
	}
	args, wait := takeWait(args)
	args, help := takeHelp(args)
	if help {
		if len(args) == 0 {
			return helpCommand(nil)
		}
		if args[0] == "service" {
			fmt.Fprint(os.Stdout, serviceHelpText())
			return 0
		}
		if args[0] == "update" {
			return helpCommand([]string{"update"})
		}
		if method, _ := catalogMethod(args); method == "" && args[0] == "engine" {
			fmt.Fprintln(os.Stdout, "vilox engine install --runtime DIR | start [--runtime DIR] [--if-needed] | status | stop [--drain] [--wait]")
			return 0
		}
		return helpCommand(args)
	}
	// The service commands own this machine's launchd registration locally.
	// Routing them through the Engine RPC would let uninstall stop the very
	// process serving the request.
	if args[0] == "service" {
		return serviceCommand(*root, args[1:])
	}
	// vilox update publishes a verified payload locally and only then nudges
	// the Engine; the download/verify/stage chain never lives inside the RPC.
	if args[0] == "update" {
		return updateCommand(*root, *socket, args[1:], managed)
	}
	method, params, parseErr := catalogInvocation(args)
	if parseErr != nil {
		writeCLIError(os.Stderr, errors.New("INVALID_REQUEST: "+parseErr.Error()))
		return 64
	}
	if method == "" {
		// Catalog miss: enabled platform plugins project their actions
		// onto vilox <namespace> <action>. Resolution needs one plugin.list
		// round trip; the projection itself stays a thin plugin.invoke call.
		if *socket == "" {
			*socket = client.Socket(*root)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		c, err := connectEngineContext(ctx, *root, *socket, true)
		if err != nil {
			writeCLIError(os.Stderr, err)
			return cliErrorExit(err)
		}
		defer c.HTTP.CloseIdleConnections()
		if err := checkEngine(ctx, c, "CLI"); err != nil {
			writeCLIError(os.Stderr, err)
			return cliErrorExit(err)
		}
		return pluginProjectionCommand(ctx, c, commandWorkspace, *application, args)
	}
	if *socket == "" {
		*socket = client.Socket(*root)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// engine.events observes an operator-started Engine; it must not start one.
	c, err := connectEngineContext(ctx, *root, *socket, method != "engine.events")
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	defer c.HTTP.CloseIdleConnections()
	if method != "engine.status" {
		if err := checkEngine(ctx, c, "CLI"); err != nil {
			writeCLIError(os.Stderr, err)
			return cliErrorExit(err)
		}
	}
	resolvedWorkspace, selectedApplication, err := resolveCommandSelection(ctx, c, commandWorkspace, *application, method, params)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	params, err = applyApplicationParam(method, params, selectedApplication)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	if method == "engine.events" {
		return eventsCommand(ctx, c, resolvedWorkspace, os.Stdout)
	}
	// The invoking terminal and the background Engine can have different
	// access to protected folders on macOS. Keep the file prompt outside
	// the Engine request. Relative paths belong to the selected workspace.
	if file, ok := params["file"].(string); method == "run.import" && ok && filepath.IsAbs(file) {
		staged, err := stageRunArchive(file)
		if err != nil {
			writeCLIError(os.Stderr, err)
			return cliErrorExit(err)
		}
		defer os.Remove(staged)
		params["file"] = staged
	}
	result, err := c.Call(ctx, method, resolvedWorkspace, params)
	if err != nil {
		writeCLIError(os.Stderr, err)
		return cliErrorExit(err)
	}
	if method == "run.start" && wait {
		result, err = waitForRun(ctx, c, resolvedWorkspace, result)
		if err != nil {
			writeRunWaitError(os.Stderr, result, err)
			return cliErrorExit(err)
		}
	}
	// A successful mutation can carry a null result (run.cancel, agent.cancel).
	// Print canonical JSON for it instead of an empty line that no JSON
	// consumer can decode.
	if len(result) == 0 {
		fmt.Println("null")
	} else {
		fmt.Println(string(result))
	}
	if client.NativeFailed(method, result) {
		return 69
	}
	return 0
}

func checkEngine(ctx context.Context, c *client.Client, who string) error {
	body, err := c.Call(ctx, "engine.status", "", map[string]any{})
	if err != nil {
		return err
	}
	var status struct {
		Protocol string `json:"protocolVersion"`
		Schema   string `json:"schemaHash"`
	}
	if json.Unmarshal(body, &status) != nil || status.Protocol != contracts.ProtocolVersion || status.Schema != contracts.SchemaHash {
		return fmt.Errorf("ENGINE_HANDSHAKE_FAILED: engine and %s contracts do not match. Check vilox version and allow the Engine to finish handover. Use the managed launcher from scripts/install.sh and restart the MCP process", who)
	}
	return nil
}

func eventsCommand(ctx context.Context, c *client.Client, workspace string, output io.Writer) int {
	if err := c.FollowEvents(ctx, "workspace="+workspace, "", output); err != nil {
		if ctx.Err() != nil {
			return cliErrorExit(ctx.Err())
		}
		writeCLIError(os.Stderr, err)
		return 74
	}
	return 0
}
