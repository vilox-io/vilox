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
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"golang.org/x/mod/modfile"
)

const (
	pluginTemplateVersion = "0.1.0"
	pluginTemplateCommand = "hello"
	pluginTemplateNext    = "GOWORK=off go mod tidy && GOWORK=off go mod vendor && vilox plugin check . && vilox plugin build ."
)

const pluginAuthorCreateUsage = "vilox plugin create [DIR] [--id ID] [--name NAME]"
const pluginAuthorCheckUsage = "vilox plugin check [DIR]"
const pluginAuthorBuildUsage = "vilox plugin build [DIR]"

const pluginTemplateMain = `package main

import (
	"context"

	"github.com/vilox-io/vilox/sdk/plugin"
)

func main() {
	plugin.Commands{
		%q: hello,
	}.Main()
}

func hello(_ context.Context, input plugin.Object) (plugin.Object, error) {
	if err := plugin.CheckFields(input, "name"); err != nil {
		return nil, err
	}
	raw, present := input["name"]
	name, ok := raw.(string)
	if present && !ok {
		return nil, plugin.ErrorCode("PLUGIN_COMMAND_INPUT_INVALID")
	}
	if name == "" {
		name = "Vilox"
	}
	return plugin.Object{"message": "Hello, " + name + "!"}, nil
}
`

var pluginAuthorHelpEntries = []struct {
	name string
	text string
}{
	{"plugin create", pluginAuthorCreateUsage + "\n  Create a Go plugin scaffold with plugin.json, go.mod, and main.go. Runs locally; never starts the Engine.\n"},
	{"plugin check", pluginAuthorCheckUsage + "\n  Validate a source manifest and show versions, caller fields, host injection and result schemas. Runs locally; never starts the Engine.\n"},
	{"plugin build", pluginAuthorBuildUsage + "\n  Compile a vendored Go plugin with GOWORK=off and print the installable package directory. Runs locally; never starts the Engine.\n"},
}

type pluginTemplateFile struct {
	name string
	body []byte
}

type pluginCreateOptions struct {
	dir     string
	id      string
	name    string
	idSet   bool
	nameSet bool
}

type pluginAuthorResult struct {
	Root    string             `json:"root"`
	Files   []string           `json:"files,omitempty"`
	Next    string             `json:"next,omitempty"`
	Package string             `json:"package,omitempty"`
	Check   *pluginSourceCheck `json:"check,omitempty"`
	extensions.Manifest
}

type pluginSourceCheck struct {
	ProductVersion     string                               `json:"productVersion"`
	SDKRequirement     string                               `json:"sdkRequirement,omitempty"`
	ProtocolVersion    string                               `json:"protocolVersion"`
	ProtocolCompatible bool                                 `json:"protocolCompatible"`
	Actions            map[string]extensions.ActionContract `json:"actions"`
}

func pluginAuthorSubcommand(name string) bool {
	return name == "create" || name == "check" || name == "build"
}

func pluginAuthorCommand(root string, args []string) int {
	if len(args) == 0 {
		return usageError("vilox plugin create|check|build")
	}
	switch args[0] {
	case "create":
		return pluginCreateCommand(args[1:])
	case "check":
		return pluginCheckCommand(args[1:])
	case "build":
		return pluginBuildCommand(root, args[1:])
	default:
		return usageError("vilox plugin create|check|build")
	}
}

func writePluginAuthorHelp(output io.Writer, prefix string) bool {
	matched := false
	for _, entry := range pluginAuthorHelpEntries {
		if strings.HasPrefix(entry.name, prefix) {
			fmt.Fprint(output, entry.text)
			matched = true
		}
	}
	return matched
}

func pluginAuthorHelpCommand(output io.Writer, args []string) bool {
	if len(args) < 2 || args[0] != "plugin" {
		return false
	}
	return writePluginAuthorHelp(output, strings.Join(args, " "))
}

func pluginAuthorHelpAppendix(output io.Writer, args []string) {
	query := strings.Join(args, " ")
	if query == "" || query == "plugin" {
		writePluginAuthorHelp(output, "")
	}
}

func printPluginAuthorHelp(name string) {
	writePluginAuthorHelp(os.Stdout, "plugin "+name)
}

func pluginAuthorDirectory(args []string) (string, bool, error) {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			return "", true, nil
		}
	}
	if len(args) > 1 {
		return "", false, errors.New("expected at most one directory")
	}
	if len(args) == 1 {
		if args[0] == "" || strings.HasPrefix(args[0], "-") {
			return "", false, errors.New("expected a directory")
		}
		return args[0], false, nil
	}
	return ".", false, nil
}

func parsePluginCreateArgs(args []string) (pluginCreateOptions, bool, error) {
	options := pluginCreateOptions{}
	flags := flag.NewFlagSet("plugin create", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&options.id, "id", "", "")
	flags.StringVar(&options.name, "name", "", "")
	var paths []string
	for len(args) > 0 {
		if err := flags.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return options, true, nil
			}
			return options, false, err
		}
		args = flags.Args()
		if len(args) == 0 {
			break
		}
		paths = append(paths, args[0])
		args = args[1:]
	}
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "id":
			options.idSet = true
		case "name":
			options.nameSet = true
		}
	})
	if len(paths) > 1 {
		return options, false, errors.New("expected at most one directory")
	}
	if len(paths) == 1 {
		if paths[0] == "" {
			return options, false, errors.New("directory is required")
		}
		options.dir = paths[0]
	} else {
		options.dir = "."
	}
	if options.idSet && options.id == "" {
		return options, false, errors.New("--id requires a non-empty value")
	}
	if options.nameSet && strings.TrimSpace(options.name) == "" {
		return options, false, errors.New("--name requires a non-empty value")
	}
	return options, false, nil
}

func pluginCreateCommand(args []string) int {
	options, help, err := parsePluginCreateArgs(args)
	if help {
		printPluginAuthorHelp("create")
		return 0
	}
	if err != nil {
		return pluginAuthorUsageFailure(err, pluginAuthorCreateUsage)
	}
	root, err := filepath.Abs(options.dir)
	if err != nil {
		return pluginAuthorFailure(err)
	}
	id := options.id
	if !options.idSet {
		id = filepath.Base(root)
	}
	name := options.name
	if !options.nameSet {
		name = id
	}
	command := strings.ReplaceAll(id, ".", "-")
	manifest := extensions.Manifest{
		SchemaVersion: 2,
		ID:            id,
		Name:          name,
		Version:       pluginTemplateVersion,
		Kind:          "cli",
		Description:   "A Vilox Go plugin.",
		Command:       command,
		Entrypoint:    id,
		Commands: []extensions.Command{{
			Name:        pluginTemplateCommand,
			Description: "Return a greeting for the supplied name.",
		}},
		Actions: []extensions.Action{{
			ID:          "hello.greet",
			Name:        "Say hello",
			Description: "Return a greeting for the supplied name.",
			Effect:      "read",
			Command:     pluginTemplateCommand,
			Input:       json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"additionalProperties":false}`),
			Output:      json.RawMessage(`{"type":"object","properties":{"message":{"type":"string"}},"required":["message"],"additionalProperties":false}`),
			UI: &contracts.PluginActionUI{
				Placements:  []string{"page"},
				Fields:      []contracts.PluginUIField{{Key: "name", Label: "Name", Control: "text"}},
				SubmitLabel: "Say hello",
				ResultKey:   "message",
			},
			CLI: &extensions.ActionCLI{
				Namespace: command,
				Action:    pluginTemplateCommand,
			},
		}},
	}
	manifestBody, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return pluginAuthorFailure(err)
	}
	goMod := fmt.Sprintf("module example.com/%s\n\ngo 1.26.0\n\nrequire github.com/vilox-io/vilox %s\n", id, "v"+buildVersion)
	files := []pluginTemplateFile{
		{name: "plugin.json", body: append(manifestBody, '\n')},
		{name: "go.mod", body: []byte(goMod)},
		{name: "main.go", body: []byte(fmt.Sprintf(pluginTemplateMain, pluginTemplateCommand))},
	}
	if err = writePluginScaffold(root, files); err != nil {
		return pluginAuthorFailure(err)
	}
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, file.name)
	}
	return writePluginAuthorResult(pluginAuthorResult{
		Root:     root,
		Files:    names,
		Next:     pluginTemplateNext,
		Manifest: manifest,
	})
}

func pluginCheckCommand(args []string) int {
	dir, help, err := pluginAuthorDirectory(args)
	if help {
		printPluginAuthorHelp("check")
		return 0
	}
	if err != nil {
		return pluginAuthorUsageFailure(err, pluginAuthorCheckUsage)
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return pluginAuthorFailure(err)
	}
	manifest, err := readPluginSourceManifest(root)
	if err != nil {
		return pluginAuthorFailure(err)
	}
	check := &pluginSourceCheck{
		ProductVersion:     buildVersion,
		ProtocolVersion:    contracts.ProtocolVersion,
		ProtocolCompatible: extensions.ProtocolCompatible(contracts.ProtocolVersion, manifest.MinProtocol),
		Actions:            make(map[string]extensions.ActionContract, len(manifest.Actions)),
	}
	for _, action := range manifest.Actions {
		contract, err := action.Contract()
		if err != nil {
			return pluginAuthorFailure(fmt.Errorf("%w: %s", err, action.ID))
		}
		check.Actions[action.ID] = contract
	}
	// A manifest can also describe a standalone executable with no Go module.
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err == nil {
		module, err := modfile.ParseLax("go.mod", data, nil)
		if err != nil {
			return pluginAuthorFailure(fmt.Errorf("PLUGIN_GO_MOD_INVALID: %w", err))
		}
		for _, dependency := range module.Require {
			if dependency.Mod.Path == "github.com/vilox-io/vilox" {
				check.SDKRequirement = dependency.Mod.Version
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return pluginAuthorFailure(err)
	}
	return writePluginAuthorResult(pluginAuthorResult{Root: root, Manifest: manifest, Check: check})
}

func pluginBuildCommand(root string, args []string) int {
	dir, help, err := pluginAuthorDirectory(args)
	if help {
		printPluginAuthorHelp("build")
		return 0
	}
	if err != nil {
		return pluginAuthorUsageFailure(err, pluginAuthorBuildUsage)
	}
	source, err := filepath.Abs(dir)
	if err != nil {
		return pluginAuthorFailure(err)
	}
	manifest, err := readPluginSourceManifest(source)
	if err != nil {
		return pluginAuthorFailure(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	built, err := extensions.BuildGoPlugin(ctx, extensions.Manager{Root: root}, source, nil)
	if err != nil {
		return pluginAuthorFailure(err)
	}
	built, err = filepath.Abs(built)
	if err != nil {
		return pluginAuthorFailure(err)
	}
	return writePluginAuthorResult(pluginAuthorResult{Root: source, Package: built, Manifest: manifest})
}

func writePluginScaffold(root string, files []pluginTemplateFile) error {
	info, statErr := os.Stat(root)
	existed := statErr == nil
	if statErr == nil && !info.IsDir() {
		return fmt.Errorf("INVALID_REQUEST: plugin path is not a directory: %s", root)
	}
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return err
	}
	written := make([]string, 0, len(files))
	cleanup := func() {
		for index := len(written) - 1; index >= 0; index-- {
			_ = os.Remove(written[index])
		}
		if !existed {
			_ = os.Remove(root)
		}
	}
	for _, file := range files {
		path := filepath.Join(root, file.name)
		if err := writeNewFile(path, string(file.body)); err != nil {
			cleanup()
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("PLUGIN_ALREADY_EXISTS: %s", path)
			}
			return err
		}
		written = append(written, path)
	}
	if _, err := extensions.ReadSourceManifest(root); err != nil {
		cleanup()
		return err
	}
	return nil
}

func readPluginSourceManifest(dir string) (extensions.Manifest, error) {
	manifest, err := extensions.ReadSourceManifest(dir)
	if errors.Is(err, os.ErrNotExist) {
		return extensions.Manifest{}, fmt.Errorf("PLUGIN_MANIFEST_NOT_FOUND: %s", filepath.Join(dir, "plugin.json"))
	}
	return manifest, err
}

func pluginAuthorUsageFailure(err error, usage string) int {
	return pluginAuthorFailure(errors.New("INVALID_REQUEST: " + err.Error() + "; " + usage))
}

func pluginAuthorFailure(err error) int {
	writeCLIError(os.Stderr, err)
	return cliErrorExit(err)
}

func writePluginAuthorResult(result pluginAuthorResult) int {
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		return 1
	}
	return 0
}
