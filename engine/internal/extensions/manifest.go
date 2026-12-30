// Package extensions manages optional CLI commands and testing assets.
// Company-specific actions belong to extension executables. The Engine may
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

	"github.com/vilox-io/vilox/engine/contracts"
)

type Command struct {
	Stdio       bool   `json:"stdio,omitempty"`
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
	SearchSources []string `json:"searchSources,omitempty"`
	Search        string   `json:"search"`
	Read          string   `json:"read"`
	Publish       string   `json:"publish"`
}

// Action is one machine-readable contract entry of a plugin: a stable ID,
// effect level, guard required for a write-level action, the plugin command
// that executes it, and JSON schemas the Engine validates input and output
// against.
type Action struct {
	Provides        *contracts.CapabilityOffer `json:"provides,omitempty"`
	UI              *contracts.PluginActionUI  `json:"ui,omitempty"`
	DeviceEndpoints []DeviceEndpoint           `json:"deviceEndpoints,omitempty"`
	ID              string                     `json:"id"`
	Name            string                     `json:"name"`
	Description     string                     `json:"description,omitempty"`
	Effect          string                     `json:"effect"`
	Guard           string                     `json:"guard,omitempty"`
	Command         string                     `json:"command"`
	Input           json.RawMessage            `json:"input,omitempty"`
	Output          json.RawMessage            `json:"output,omitempty"`
	ResourceInputs  []ResourceInput            `json:"resourceInputs,omitempty"`
	CLI             *ActionCLI                 `json:"cli,omitempty"`
}

type DeviceEndpoint struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
}

type ResourceInput struct {
	Name        string `json:"name"`
	Accepts     string `json:"accepts"`
	Required    bool   `json:"required"`
	Description string `json:"description,omitempty"`
}

// ActionCLI projects an action into the host CLI namespace, such as
// "mobile-ci build" with action "list".
type ActionCLI struct {
	Namespace string `json:"namespace"`
	Action    string `json:"action"`
}

// RequirementEnv declares one environment variable or settings key a plugin
// expects. Secrets are never echoed; a missing required entry disables the
// actions that depend on it.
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
	Artifacts     map[string]contracts.PluginArtifact `json:"artifacts,omitempty"`
	Isolation     *contracts.PluginIsolation          `json:"isolation,omitempty"`
	SchemaVersion int                                 `json:"schemaVersion"`
	ID            string                              `json:"id"`
	Name          string                              `json:"name"`
	Version       string                              `json:"version"`
	Kind          string                              `json:"kind"`
	Description   string                              `json:"description"`
	Family        *Family                             `json:"family,omitempty"`
	Command       string                              `json:"command,omitempty"`
	Entrypoint    string                              `json:"entrypoint,omitempty"`
	Runtime       string                              `json:"runtime,omitempty"`
	Commands      []Command                           `json:"commands,omitempty"`
	Decoders      []Decoder                           `json:"decoders,omitempty"`
	Sources       []Source                            `json:"sources,omitempty"`
	ResolveApp    *ResolveApp                         `json:"resolveApp,omitempty"`
	Descriptor    *DescriptorCommand                  `json:"descriptor,omitempty"`
	Context       *ContextCommands                    `json:"context,omitempty"`
	Migrations    []Migration                         `json:"migrations,omitempty"`
	Environment   *Environment                        `json:"environment,omitempty"`
	Settings      []Setting                           `json:"settings,omitempty"`
	Actions       []Action                            `json:"actions,omitempty"`
	Requires      *Requirements                       `json:"requires,omitempty"`
	MinProtocol   string                              `json:"minProtocol,omitempty"`
}

type Installed struct {
	SourceDigest  string `json:"-"`
	PackageDigest string `json:"-"`
	Manifest
	EntryRef  contracts.CatalogEntryRef `json:"entryRef"`
	Enabled   bool                      `json:"enabled"`
	Directory string                    `json:"directory"`
	Problem   string                    `json:"problem,omitempty"`
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[.-][a-z0-9]+)*$`)
var version = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?$`)
var captureHost = regexp.MustCompile(`^(?:\*\.)?(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var settingKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

func RelativePath(path string) bool {
	return path != "" && path != "." && !filepath.IsAbs(path) && filepath.Clean(path) == path && path != ".." && !strings.HasPrefix(path, ".."+string(filepath.Separator)) && !strings.ContainsAny(path, "\\\x00")
}

func ReadManifest(directory string) (Manifest, error) {
	return readManifest(directory, true)
}

// ReadSourceManifest validates a plugin source package before it has been
// compiled. It applies the same manifest rules as ReadManifest but does not
// require the generated entrypoint or repository files to exist yet.
func ReadSourceManifest(directory string) (Manifest, error) {
	return readManifest(directory, false)
}

func readManifest(directory string, verifyFiles bool) (Manifest, error) {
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
	if m.SchemaVersion != 2 {
		return m, fmt.Errorf("PLUGIN_SCHEMA_VERSION_UNSUPPORTED: %d (expected 2)", m.SchemaVersion)
	}
	if !identifier.MatchString(m.ID) || !version.MatchString(m.Version) || strings.TrimSpace(m.Name) == "" {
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
		if m.Isolation != nil && (m.Isolation.Host == "" || !declaredCommand(m.Commands, m.Isolation.SelfCheck) || m.Runtime != "") {
			return m, errors.New("PLUGIN_ISOLATION_INVALID")
		}
		if err = validateCommandNamespaces(m.Commands); err != nil {
			return m, err
		}
		if verifyFiles {
			if err = regularFile(directory, m.Entrypoint); err != nil {
				return m, err
			}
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
			if verifyFiles {
				if err = regularFile(directory, decoder.SchemaPath); err != nil {
					return m, err
				}
			}
			if decoder.ContextSchemaPath != "" {
				if !RelativePath(decoder.ContextSchemaPath) {
					return m, errors.New("PLUGIN_DECODER_CONTEXT_SCHEMA_INVALID")
				}
				if verifyFiles {
					if err = regularFile(directory, decoder.ContextSchemaPath); err != nil {
						return m, err
					}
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
			for _, id := range m.Context.SearchSources {
				if !identifier.MatchString(id) {
					return m, errors.New("PLUGIN_CONTEXT_SOURCE_INVALID")
				}
			}
			if !declaredCommand(m.Commands, m.Context.Search) || !declaredCommand(m.Commands, m.Context.Read) || !declaredCommand(m.Commands, m.Context.Publish) {
				return m, errors.New("PLUGIN_CONTEXT_INVALID")
			}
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
		declaredSettings := map[string]*Setting{}
		for i := range m.Settings {
			setting := &m.Settings[i]
			if !settingKey.MatchString(setting.Key) || declaredSettings[setting.Key] != nil || strings.TrimSpace(setting.Label) == "" || setting.Label != strings.TrimSpace(setting.Label) || setting.Hint != strings.TrimSpace(setting.Hint) {
				return m, errors.New("PLUGIN_SETTING_INVALID")
			}
			declaredSettings[setting.Key] = setting
		}
		if m.Requires != nil {
			for _, requirement := range m.Requires.Settings {
				setting := declaredSettings[requirement.Key]
				if setting == nil {
					return m, errors.New("PLUGIN_SETTING_UNKNOWN")
				}
				setting.Secret = setting.Secret || requirement.Secret
			}
		}
		if err = validateActionsContract(m); err != nil {
			return m, err
		}
	default:
		return m, errors.New("PLUGIN_KIND_UNSUPPORTED")
	}
	return m, nil
}

var actionID = regexp.MustCompile(`^[a-z][a-z0-9]*(?:\.[a-z][a-z0-9]*)+$`)
var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// validateActionsContract enforces the action contract: actions carry a valid
// effect and guard, reference declared commands, and parse as JSON schemas;
// requires fields are well-formed.
func validateActionsContract(m Manifest) error {
	for _, action := range m.Actions {
		if action.Provides != nil && (len(m.Settings) > 0 || m.Requires != nil && (len(m.Requires.Env) > 0 || len(m.Requires.Settings) > 0)) {
			return errors.New("PLUGIN_CAPABILITY_MUTABLE_SETTINGS")
		}
	}
	if err := validateOffers(m.Actions); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, action := range m.Actions {
		if !actionID.MatchString(action.ID) || seen[action.ID] || strings.TrimSpace(action.Name) == "" {
			return errors.New("PLUGIN_ACTION_INVALID")
		}
		seen[action.ID] = true
		switch action.Effect {
		case "read", "write", "execute", "admin":
		default:
			return errors.New("PLUGIN_ACTION_EFFECT_INVALID")
		}
		switch action.Guard {
		case "", "none":
		case "confirm":
			if action.Effect == "read" {
				return errors.New("PLUGIN_ACTION_GUARD_INVALID")
			}
		default:
			return errors.New("PLUGIN_ACTION_GUARD_INVALID")
		}
		if !declaredCommand(m.Commands, action.Command) {
			return fmt.Errorf("PLUGIN_ACTION_COMMAND_INVALID: %s references %q", action.ID, action.Command)
		}
		for _, schema := range []json.RawMessage{action.Input, action.Output} {
			if len(schema) == 0 {
				continue
			}
			var document map[string]any
			if contracts.DecodeJSON(schema, &document) != nil || document == nil {
				return errors.New("PLUGIN_ACTION_SCHEMA_INVALID")
			}
		}
		if action.UI != nil {
			if err := contracts.Validate("PluginActionUI", action.UI); err != nil {
				return fmt.Errorf("PLUGIN_ACTION_UI_INVALID: %w", err)
			}
			if err := validateActionUI(action); err != nil {
				return err
			}
		}
		seenInputs := map[string]bool{}
		endpoints := map[string]bool{}
		for _, endpoint := range action.DeviceEndpoints {
			if !identifier.MatchString(endpoint.Name) || endpoints[endpoint.Name] || endpoint.Protocol != "tcp" || endpoint.Port < 1 || endpoint.Port > 65535 {
				return errors.New("PLUGIN_DEVICE_ENDPOINT_INVALID")
			}
			endpoints[endpoint.Name] = true
		}
		for _, resourceInput := range action.ResourceInputs {
			if !identifier.MatchString(resourceInput.Name) || seenInputs[resourceInput.Name] || resourceInput.Accepts == "" || resourceInput.Accepts != strings.TrimSpace(resourceInput.Accepts) || strings.ContainsAny(resourceInput.Accepts, " \t\r\n") {
				return errors.New("PLUGIN_ACTION_RESOURCE_INPUT_INVALID")
			}
			seenInputs[resourceInput.Name] = true
		}
		if action.CLI != nil {
			namespace := strings.Join(strings.Fields(action.CLI.Namespace), " ")
			if namespace == "" || namespace != action.CLI.Namespace || strings.ContainsAny(action.CLI.Action, " \t\r\n") || action.CLI.Action == "" {
				return errors.New("PLUGIN_ACTION_CLI_INVALID")
			}
			for _, part := range strings.Fields(namespace) {
				if !identifier.MatchString(part) {
					return errors.New("PLUGIN_ACTION_CLI_INVALID")
				}
			}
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

func (a Action) CheckGuard(confirmed bool) error {
	switch a.Guard {
	case "", "none":
		return nil
	case "confirm":
		if confirmed {
			return nil
		}
		return errors.New("PLUGIN_ACTION_CONFIRMATION_REQUIRED")
	default:
		return errors.New("PLUGIN_ACTION_GUARD_INVALID")
	}
}

func ValidateActionValue(schema json.RawMessage, value any, code string) error {
	if len(schema) == 0 {
		return nil
	}
	var document map[string]any
	if err := contracts.DecodeJSON(schema, &document); err != nil {
		return errors.New("PLUGIN_ACTION_SCHEMA_INVALID")
	}
	if err := contracts.ValidateJSONSchema(document, value); err != nil {
		return errors.New(code)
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
