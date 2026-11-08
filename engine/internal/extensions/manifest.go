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
	SchemaVersion int            `json:"schemaVersion"`
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Version       string         `json:"version"`
	Kind          string         `json:"kind"`
	Description   string         `json:"description"`
	Family        *Family        `json:"family,omitempty"`
	Command       string         `json:"command,omitempty"`
	Entrypoint    string         `json:"entrypoint,omitempty"`
	Runtime       string         `json:"runtime,omitempty"`
	Commands      []Command      `json:"commands,omitempty"`
	Decoders      []Decoder      `json:"decoders,omitempty"`
	DeviceBridges []DeviceBridge `json:"deviceBridges,omitempty"`
	Templates     []Template     `json:"templates,omitempty"`
	Assets        []Asset        `json:"assets,omitempty"`
}

type Installed struct {
	Manifest
	Enabled   bool   `json:"enabled"`
	Directory string `json:"directory"`
	Problem   string `json:"problem,omitempty"`
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[.-][a-z0-9]+)*$`)
var version = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?$`)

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
	case "testing":
		if m.Command != "" || m.Entrypoint != "" || m.Runtime != "" || len(m.Commands) != 0 || len(m.Decoders) != 0 || len(m.DeviceBridges) != 0 || len(m.Templates) == 0 && len(m.Assets) == 0 {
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
