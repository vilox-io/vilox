// Package extensions manages optional CLI commands and testing assets.
// Company-specific operations belong to extension executables. The Engine may
// execute explicit decoder and device bridge contributions, never arbitrary CLI commands.
package extensions

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Command struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type Decoder struct {
	ID                string `json:"id"`
	Command           string `json:"command"`
	SchemaPath        string `json:"schemaPath"`
	ContextSchemaPath string `json:"contextSchema,omitempty"`
	StreamCommand     string `json:"streamCommand,omitempty"`
}

type DeviceBridge struct {
	ID         string `json:"id"`
	Command    string `json:"command"`
	SchemaPath string `json:"schemaPath"`
	DevicePort int    `json:"devicePort,omitempty"`
}

// Source is a data source declared by a plugin. The Engine routes knowledge
// and code reads to the plugin command declared by Context and protocol
// descriptors to Descriptor; it never imports a plugin implementation.
type Source struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Name        string `json:"name,omitempty"`
	Repository  string `json:"repository,omitempty"`
	Directory   string `json:"directory,omitempty"`
	Description string `json:"description,omitempty"`
}

// ResolveApp maps tested-package facts to the commit of every plugin source:
// stdin {platform, source, build, commit, workspace}; stdout
// {commits: {<sourceId>: sha}, fallback: {<sourceId>: true}}.
type ResolveApp struct {
	Command string `json:"command"`
}

// Descriptor compiles one protocol commit. The Engine invokes it as
// "<command> --commit <sha> --out <file>" and reads the written file.
type DescriptorCommand struct {
	Command string `json:"command"`
}

// ContextCommands read and publish plugin sources. Search receives
// {query, kinds} and returns {results}; read receives {ref} and returns
// {ref, body, commit?}; publish receives {title, body, source, ref, tags}
// and returns {url}.
type ContextCommands struct {
	Search  string `json:"search"`
	Read    string `json:"read"`
	Publish string `json:"publish"`
}

type Action struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Command     string          `json:"command"`
	Input       json.RawMessage `json:"input,omitempty"`
}

type Migration struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Command string          `json:"command"`
	Input   json.RawMessage `json:"input"`
}

type Environment struct {
	Command      string   `json:"command"`
	Options      []string `json:"options"`
	CaptureHosts []string `json:"captureHosts,omitempty"`
}

type Template struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Source      string         `json:"source"`
	SourceKind  string         `json:"sourceKind"`
	MockScopes  map[string]any `json:"mockScopes,omitempty"`
}

type Asset struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Path string `json:"path"`
}

type Family struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Manifest struct {
	SchemaVersion int                `json:"schemaVersion"`
	ID            string             `json:"id"`
	Name          string             `json:"name"`
	Version       string             `json:"version"`
	Kind          string             `json:"kind"`
	Description   string             `json:"description"`
	Family        *Family            `json:"family,omitempty"`
	Command       string             `json:"command,omitempty"`
	Entrypoint    string             `json:"entrypoint,omitempty"`
	Runtime       string             `json:"runtime,omitempty"`
	Commands      []Command          `json:"commands,omitempty"`
	Decoders      []Decoder          `json:"decoders,omitempty"`
	DeviceBridges []DeviceBridge     `json:"deviceBridges,omitempty"`
	Sources       []Source           `json:"sources,omitempty"`
	ResolveApp    *ResolveApp        `json:"resolveApp,omitempty"`
	Descriptor    *DescriptorCommand `json:"descriptor,omitempty"`
	Context       *ContextCommands   `json:"context,omitempty"`
	Actions       []Action           `json:"actions,omitempty"`
	Migrations    []Migration        `json:"migrations,omitempty"`
	Environment   *Environment       `json:"environment,omitempty"`
	Templates     []Template         `json:"templates,omitempty"`
	Assets        []Asset            `json:"assets,omitempty"`
}

type Installed struct {
	Manifest
	Enabled   bool   `json:"enabled"`
	Directory string `json:"directory"`
	Problem   string `json:"problem,omitempty"`
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[.-][a-z0-9]+)*$`)
var version = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?$`)
var captureHost = regexp.MustCompile(`^(?:\*\.)?(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func RelativePath(path string) bool {
	return path != "" && path != "." && !filepath.IsAbs(path) && filepath.Clean(path) == path && path != ".." && !strings.HasPrefix(path, ".."+string(filepath.Separator)) && !strings.ContainsAny(path, "\\\x00")
}

func ReadManifest(directory string) (Manifest, error) {
	var m Manifest
	f, err := os.Open(filepath.Join(directory, "vilox-plugin.json"))
	if err != nil {
		return m, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err = d.Decode(&m); err != nil {
		return m, fmt.Errorf("PLUGIN_MANIFEST_INVALID: %w", err)
	}
	if d.Decode(new(any)) != io.EOF {
		return m, errors.New("PLUGIN_MANIFEST_INVALID")
	}
	if m.SchemaVersion != 1 || !identifier.MatchString(m.ID) || !version.MatchString(m.Version) || strings.TrimSpace(m.Name) == "" {
		return m, errors.New("PLUGIN_MANIFEST_INVALID")
	}
	if m.Family != nil && (!identifier.MatchString(m.Family.ID) || strings.TrimSpace(m.Family.Name) == "") {
		return m, errors.New("PLUGIN_FAMILY_INVALID")
	}
	switch m.Kind {
	case "cli":
		if !identifier.MatchString(m.Command) || strings.Contains(m.Command, ".") || !RelativePath(m.Entrypoint) || len(m.Templates) != 0 || len(m.Assets) != 0 || m.Runtime != "" && filepath.Base(m.Runtime) != m.Runtime {
			return m, errors.New("PLUGIN_CLI_MANIFEST_INVALID")
		}
		if err = validateCommandNamespaces(m.Commands); err != nil {
			return m, err
		}
		if err = regularFile(directory, m.Entrypoint); err != nil {
			return m, err
		}
		seen := map[string]bool{}
		for _, decoder := range m.Decoders {
			declared := 0
			for _, command := range m.Commands {
				if command.Name == decoder.Command {
					declared++
				}
			}
			if !identifier.MatchString(decoder.ID) || seen[decoder.ID] || decoder.Command == "" || declared != 1 || strings.Join(strings.Fields(decoder.Command), " ") != decoder.Command || !RelativePath(decoder.SchemaPath) {
				return m, errors.New("PLUGIN_DECODER_MANIFEST_INVALID")
			}
			seen[decoder.ID] = true
			if decoder.StreamCommand != "" {
				declared = 0
				for _, command := range m.Commands {
					if command.Name == decoder.StreamCommand {
						declared++
					}
				}
				if declared != 1 || strings.Join(strings.Fields(decoder.StreamCommand), " ") != decoder.StreamCommand {
					return m, errors.New("PLUGIN_DECODER_STREAM_COMMAND_INVALID")
				}
			}
			if err = regularFile(directory, decoder.SchemaPath); err != nil {
				return m, err
			}
			if decoder.ContextSchemaPath != "" {
				if !RelativePath(decoder.ContextSchemaPath) {
					return m, errors.New("PLUGIN_DECODER_CONTEXT_SCHEMA_INVALID")
				}
				if err = regularFile(directory, decoder.ContextSchemaPath); err != nil {
					return m, err
				}
			}
		}
		seen = map[string]bool{}
		for _, bridge := range m.DeviceBridges {
			declared := 0
			for _, command := range m.Commands {
				if command.Name == bridge.Command {
					declared++
				}
			}
			if !identifier.MatchString(bridge.ID) || seen[bridge.ID] || bridge.Command == "" || declared != 1 || strings.Join(strings.Fields(bridge.Command), " ") != bridge.Command || !RelativePath(bridge.SchemaPath) || bridge.DevicePort < 0 || bridge.DevicePort > 65535 {
				return m, errors.New("PLUGIN_BRIDGE_MANIFEST_INVALID")
			}
			seen[bridge.ID] = true
			if err = regularFile(directory, bridge.SchemaPath); err != nil {
				return m, err
			}
		}
		seen = map[string]bool{}
		protocolSources := false
		for _, source := range m.Sources {
			if !identifier.MatchString(source.ID) || seen[source.ID] || source.Kind != "protocol" && source.Kind != "code" && source.Kind != "knowledge" {
				return m, errors.New("PLUGIN_SOURCE_INVALID")
			}
			if source.Repository != strings.TrimSpace(source.Repository) || source.Directory != "" && !RelativePath(source.Directory) {
				return m, errors.New("PLUGIN_SOURCE_INVALID")
			}
			if source.Kind == "protocol" {
				protocolSources = true
			}
			seen[source.ID] = true
		}
		if m.ResolveApp != nil {
			if !declaredCommand(m.Commands, m.ResolveApp.Command) {
				return m, errors.New("PLUGIN_RESOLVE_APP_INVALID")
			}
		}
		if m.Descriptor != nil {
			if !declaredCommand(m.Commands, m.Descriptor.Command) {
				return m, errors.New("PLUGIN_DESCRIPTOR_INVALID")
			}
		}
		if protocolSources && m.Descriptor == nil {
			return m, errors.New("PLUGIN_DESCRIPTOR_REQUIRED")
		}
		if m.Context != nil {
			if !declaredCommand(m.Commands, m.Context.Search) || !declaredCommand(m.Commands, m.Context.Read) || !declaredCommand(m.Commands, m.Context.Publish) {
				return m, errors.New("PLUGIN_CONTEXT_INVALID")
			}
		}
		seen = map[string]bool{}
		for _, action := range m.Actions {
			if !identifier.MatchString(action.ID) || seen[action.ID] || strings.TrimSpace(action.Name) == "" || !declaredCommand(m.Commands, action.Command) {
				return m, errors.New("PLUGIN_ACTION_INVALID")
			}
			if len(action.Input) != 0 {
				var input map[string]any
				if json.Unmarshal(action.Input, &input) != nil || input == nil {
					return m, errors.New("PLUGIN_ACTION_INVALID")
				}
			}
			seen[action.ID] = true
		}
		seen = map[string]bool{}
		for _, migration := range m.Migrations {
			var input map[string]any
			if !identifier.MatchString(migration.ID) || seen[migration.ID] || strings.TrimSpace(migration.Name) == "" || !declaredCommand(m.Commands, migration.Command) || json.Unmarshal(migration.Input, &input) != nil || input == nil {
				return m, errors.New("PLUGIN_MIGRATION_INVALID")
			}
			seen[migration.ID] = true
		}
		if m.Environment != nil {
			declared := 0
			for _, command := range m.Commands {
				if command.Name == m.Environment.Command {
					declared++
				}
			}
			if m.Environment.Command == "" || declared != 1 || strings.Join(strings.Fields(m.Environment.Command), " ") != m.Environment.Command || len(m.Environment.Options) == 0 {
				return m, errors.New("PLUGIN_ENVIRONMENT_INVALID")
			}
			options := map[string]bool{}
			for _, option := range m.Environment.Options {
				if option == "" || option != strings.TrimSpace(option) || strings.ContainsAny(option, " \t\r\n") || options[option] {
					return m, errors.New("PLUGIN_ENVIRONMENT_INVALID")
				}
				options[option] = true
			}
			for _, host := range m.Environment.CaptureHosts {
				if host != strings.TrimSpace(host) || host != strings.TrimSuffix(host, ".") || len(host) > 253 || !captureHost.MatchString(strings.ToLower(host)) {
					return m, errors.New("PLUGIN_ENVIRONMENT_CAPTURE_HOST_INVALID")
				}
			}
		}
	case "testing":
		if m.Command != "" || m.Entrypoint != "" || m.Runtime != "" || len(m.Commands) != 0 || len(m.Decoders) != 0 || len(m.DeviceBridges) != 0 || len(m.Sources) != 0 || m.ResolveApp != nil || m.Descriptor != nil || m.Context != nil || len(m.Actions) != 0 || len(m.Migrations) != 0 || m.Environment != nil || len(m.Templates) == 0 && len(m.Assets) == 0 {
			return m, errors.New("PLUGIN_TESTING_MANIFEST_INVALID")
		}
		seen := map[string]bool{}
		for _, t := range m.Templates {
			if !identifier.MatchString(t.ID) || seen[t.ID] || t.Title == "" || !RelativePath(t.Source) || t.SourceKind != "typescript" {
				return m, errors.New("PLUGIN_TEMPLATE_INVALID")
			}
			seen[t.ID] = true
			if err = regularFile(directory, t.Source); err != nil {
				return m, err
			}
		}
		for _, a := range m.Assets {
			if !identifier.MatchString(a.ID) || seen[a.ID] || a.Name == "" || !RelativePath(a.Path) || a.Kind != "fixture" && a.Kind != "protocol" && a.Kind != "recipe" {
				return m, errors.New("PLUGIN_ASSET_INVALID")
			}
			seen[a.ID] = true
			if err = regularFile(directory, a.Path); err != nil {
				return m, err
			}
		}
	default:
		return m, errors.New("PLUGIN_KIND_UNSUPPORTED")
	}
	return m, nil
}

func regularFile(root, path string) error {
	info, err := os.Lstat(filepath.Join(root, path))
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("PLUGIN_REGULAR_FILE_REQUIRED")
	}
	return nil
}

func declaredCommand(commands []Command, name string) bool {
	if name == "" || strings.Join(strings.Fields(name), " ") != name {
		return false
	}
	for _, command := range commands {
		if command.Name == name {
			return true
		}
	}
	return false
}
