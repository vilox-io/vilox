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

// Descriptor resolves one protocol commit. The Engine invokes it as
// "<command> --commit <sha>" and reads the file returned on stdout.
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

// Operation is one machine-readable contract entry of a schemaVersion 2
// plugin: a stable ID, its effect level, the guard a write-level operation
// requires, the plugin command that executes it, and JSON schemas the Engine
// validates input and output against.
type Operation struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Description    string          `json:"description,omitempty"`
	Effect         string          `json:"effect"`
	Guard          string          `json:"guard,omitempty"`
	Command        string          `json:"command"`
	Input          json.RawMessage `json:"input,omitempty"`
	Output         json.RawMessage `json:"output,omitempty"`
	ResourceInputs []ResourceInput `json:"resourceInputs,omitempty"`
	CLI            *OperationCLI   `json:"cli,omitempty"`
}

type ResourceInput struct {
	Name        string `json:"name"`
	Accepts     string `json:"accepts"`
	Required    bool   `json:"required"`
	Description string `json:"description,omitempty"`
}

// OperationCLI projects an operation into the host CLI namespace, such as
// "fawkes build" with action "list".
type OperationCLI struct {
	Namespace string `json:"namespace"`
	Action    string `json:"action"`
}

// Upstream is the publishing source a store-installed plugin tracks:
// which repository, which directory inside it, which ref, and the commit
// pinned at install or update time.
type Upstream struct {
	Repo   string `json:"repo"`
	Path   string `json:"path"`
	Ref    string `json:"ref"`
	Commit string `json:"commit,omitempty"`
}

// RequirementEnv declares one environment variable or settings key a plugin
// expects. Secrets are never echoed; a missing required entry disables the
// operations that depend on it.
type RequirementEnv struct {
	Key         string `json:"key"`
	Secret      bool   `json:"secret,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Description string `json:"description,omitempty"`
}

// Requirements groups the env vars and settings keys a plugin declares.
type Requirements struct {
	Env      []RequirementEnv `json:"env,omitempty"`
	Settings []RequirementEnv `json:"settings,omitempty"`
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

// Setting declares one value the Engine reads and writes in the plugin's own
// private config file. Labels and hints are product copy owned by the plugin.
type Setting struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Hint   string `json:"hint,omitempty"`
	Secret bool   `json:"secret,omitempty"`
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
	Sources       []Source           `json:"sources,omitempty"`
	ResolveApp    *ResolveApp        `json:"resolveApp,omitempty"`
	Descriptor    *DescriptorCommand `json:"descriptor,omitempty"`
	Context       *ContextCommands   `json:"context,omitempty"`
	Actions       []Action           `json:"actions,omitempty"`
	Migrations    []Migration        `json:"migrations,omitempty"`
	Environment   *Environment       `json:"environment,omitempty"`
	Settings      []Setting          `json:"settings,omitempty"`
	SettingsPath  string             `json:"settingsPath,omitempty"`
	Operations    []Operation        `json:"operations,omitempty"`
	Upstream      *Upstream          `json:"upstream,omitempty"`
	Requires      *Requirements      `json:"requires,omitempty"`
	MinProtocol   string             `json:"minProtocol,omitempty"`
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
var settingKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

func RelativePath(path string) bool {
	return path != "" && path != "." && !filepath.IsAbs(path) && filepath.Clean(path) == path && path != ".." && !strings.HasPrefix(path, ".."+string(filepath.Separator)) && !strings.ContainsAny(path, "\\\x00")
}

// homePath is a portable "~/"-relative path declared by a plugin. It never
// escapes the user's home directory.
func homePath(path string) bool {
	return strings.HasPrefix(path, "~/") && RelativePath(strings.TrimPrefix(path, "~/"))
}

func ReadManifest(directory string) (Manifest, error) {
	var m Manifest
	f, err := os.Open(filepath.Join(directory, "plugin.json"))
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
	if m.SchemaVersion != 1 && m.SchemaVersion != 2 || !identifier.MatchString(m.ID) || !version.MatchString(m.Version) || strings.TrimSpace(m.Name) == "" {
		return m, errors.New("PLUGIN_MANIFEST_INVALID")
	}
	if m.Family != nil && (!identifier.MatchString(m.Family.ID) || strings.TrimSpace(m.Family.Name) == "") {
		return m, errors.New("PLUGIN_FAMILY_INVALID")
	}
	switch m.Kind {
	case "cli":
		if !identifier.MatchString(m.Command) || strings.Contains(m.Command, ".") || !RelativePath(m.Entrypoint) || m.Runtime != "" && filepath.Base(m.Runtime) != m.Runtime {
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
			if !identifier.MatchString(decoder.ID) || seen[decoder.ID] || !declaredCommand(m.Commands, decoder.Command) || !RelativePath(decoder.SchemaPath) {
				return m, errors.New("PLUGIN_DECODER_MANIFEST_INVALID")
			}
			seen[decoder.ID] = true
			if decoder.StreamCommand != "" {
				if !declaredCommand(m.Commands, decoder.StreamCommand) {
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
			if !declaredCommand(m.Commands, m.Environment.Command) || len(m.Environment.Options) == 0 {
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
		seenSettings := map[string]bool{}
		for _, setting := range m.Settings {
			if !settingKey.MatchString(setting.Key) || seenSettings[setting.Key] || strings.TrimSpace(setting.Label) == "" || setting.Label != strings.TrimSpace(setting.Label) || setting.Hint != strings.TrimSpace(setting.Hint) {
				return m, errors.New("PLUGIN_SETTING_INVALID")
			}
			seenSettings[setting.Key] = true
		}
		if m.SettingsPath != "" && !homePath(m.SettingsPath) {
			return m, errors.New("PLUGIN_SETTINGS_PATH_INVALID")
		}
		if err = validateV2(m); err != nil {
			return m, err
		}
	default:
		return m, errors.New("PLUGIN_KIND_UNSUPPORTED")
	}
	return m, nil
}

var operationID = regexp.MustCompile(`^[a-z][a-z0-9]*(?:\.[a-z][a-z0-9]*)+$`)
var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// validateV2 enforces the schemaVersion 2 contract: operations carry a valid
// effect and guard, reference declared commands, and parse as JSON schemas;
// upstream and requires fields are well-formed. schemaVersion 1 plugins must
// not declare v2 fields.
func validateV2(m Manifest) error {
	if m.SchemaVersion < 2 {
		if len(m.Operations) != 0 || m.Upstream != nil || m.Requires != nil || m.MinProtocol != "" {
			return errors.New("PLUGIN_V2_FIELDS_REQUIRE_SCHEMA_VERSION_2")
		}
		return nil
	}
	seen := map[string]bool{}
	for _, operation := range m.Operations {
		if !operationID.MatchString(operation.ID) || seen[operation.ID] || strings.TrimSpace(operation.Name) == "" {
			return errors.New("PLUGIN_OPERATION_INVALID")
		}
		seen[operation.ID] = true
		switch operation.Effect {
		case "read", "write", "execute", "admin":
		default:
			return errors.New("PLUGIN_OPERATION_EFFECT_INVALID")
		}
		switch operation.Guard {
		case "", "none":
		case "confirm", "review", "token-scope":
			if operation.Effect == "read" {
				return errors.New("PLUGIN_OPERATION_GUARD_INVALID")
			}
		default:
			return errors.New("PLUGIN_OPERATION_GUARD_INVALID")
		}
		if !declaredCommand(m.Commands, operation.Command) {
			return errors.New("PLUGIN_OPERATION_COMMAND_INVALID")
		}
		for _, schema := range []json.RawMessage{operation.Input, operation.Output} {
			if len(schema) == 0 {
				continue
			}
			var document map[string]any
			if json.Unmarshal(schema, &document) != nil || document == nil {
				return errors.New("PLUGIN_OPERATION_SCHEMA_INVALID")
			}
		}
		seenInputs := map[string]bool{}
		for _, resourceInput := range operation.ResourceInputs {
			if !identifier.MatchString(resourceInput.Name) || seenInputs[resourceInput.Name] || resourceInput.Accepts == "" || resourceInput.Accepts != strings.TrimSpace(resourceInput.Accepts) || strings.ContainsAny(resourceInput.Accepts, " \t\r\n") {
				return errors.New("PLUGIN_OPERATION_RESOURCE_INPUT_INVALID")
			}
			seenInputs[resourceInput.Name] = true
		}
		if operation.CLI != nil {
			namespace := strings.Join(strings.Fields(operation.CLI.Namespace), " ")
			if namespace == "" || namespace != operation.CLI.Namespace || strings.ContainsAny(operation.CLI.Action, " \t\r\n") || operation.CLI.Action == "" {
				return errors.New("PLUGIN_OPERATION_CLI_INVALID")
			}
			for _, part := range strings.Fields(namespace) {
				if !identifier.MatchString(part) {
					return errors.New("PLUGIN_OPERATION_CLI_INVALID")
				}
			}
		}
	}
	if m.Upstream != nil {
		upstream := m.Upstream
		if upstream.Repo != strings.TrimSpace(upstream.Repo) || upstream.Repo == "" || upstream.Ref != strings.TrimSpace(upstream.Ref) || upstream.Ref == "" || strings.ContainsAny(upstream.Ref, " \t\r\n") {
			return errors.New("PLUGIN_UPSTREAM_INVALID")
		}
		if !RelativePath(upstream.Path) {
			return errors.New("PLUGIN_UPSTREAM_INVALID")
		}
		if upstream.Commit != "" && !commitSHA.MatchString(upstream.Commit) {
			return errors.New("PLUGIN_UPSTREAM_INVALID")
		}
	}
	if m.Requires != nil {
		for _, group := range [][]RequirementEnv{m.Requires.Env, m.Requires.Settings} {
			seenKeys := map[string]bool{}
			for _, requirement := range group {
				if !envKey.MatchString(requirement.Key) || seenKeys[requirement.Key] {
					return errors.New("PLUGIN_REQUIRES_INVALID")
				}
				seenKeys[requirement.Key] = true
			}
		}
	}
	if m.MinProtocol != "" && !version.MatchString(m.MinProtocol) {
		return errors.New("PLUGIN_MIN_PROTOCOL_INVALID")
	}
	return nil
}

// ProtocolCompatible reports whether the host protocol version satisfies the
// plugin's declared minimum: same major version, minor at least the minimum.
// Pre-release and patch components do not widen compatibility. An empty
// minimum means the plugin runs on any host of this contract line.
func ProtocolCompatible(host, minimum string) bool {
	if minimum == "" {
		return true
	}
	hostParts, ok := semverCore(host)
	if !ok {
		return false
	}
	minParts, ok := semverCore(minimum)
	if !ok {
		return false
	}
	if hostParts[0] != minParts[0] {
		return false
	}
	if hostParts[1] != minParts[1] {
		return hostParts[1] > minParts[1]
	}
	return true
}

func semverCore(v string) ([3]int, bool) {
	var out [3]int
	core := v
	if i := strings.IndexAny(core, "-+"); i >= 0 {
		core = core[:i]
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, part := range parts {
		n := 0
		for _, c := range part {
			if c < '0' || c > '9' {
				return out, false
			}
			n = n*10 + int(c-'0')
		}
		out[i] = n
	}
	return out, true
}

var commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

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
