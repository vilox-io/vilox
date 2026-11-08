package extensions

import (
	"errors"
	"fmt"
	"strings"
)

func directCommandNamespace(name string) string {
	parts := strings.Fields(name)
	if len(parts) == 0 {
		return ""
	}
	return parts[0]
}

func validateCommandNamespaces(commands []Command) error {
	if len(commands) == 0 {
		return errors.New("PLUGIN_CLI_COMMAND_INVALID")
	}
	for _, command := range commands {
		namespace := directCommandNamespace(command.Name)
		// The host owns the namespace-level help directory.
		if !identifier.MatchString(namespace) || strings.Contains(namespace, ".") || namespace == "help" {
			return errors.New("PLUGIN_CLI_COMMAND_INVALID")
		}
	}
	return nil
}

// CLICommandOwners composes validated manifests by their direct subcommand.
// Disabled packages retain ownership; an unavailable manifest cannot establish
// that its commands are disjoint from another contribution.
func CLICommandOwners(packages []Installed, namespace string) (map[string]Installed, error) {
	owners := map[string]Installed{}
	for _, plugin := range packages {
		if plugin.Kind != "cli" || plugin.Command != namespace {
			continue
		}
		if plugin.Problem != "" {
			return nil, fmt.Errorf("PLUGIN_PACKAGE_UNAVAILABLE: %s: %s", plugin.ID, plugin.Problem)
		}
		for _, command := range plugin.Commands {
			direct := directCommandNamespace(command.Name)
			if previous, exists := owners[direct]; exists && previous.ID != plugin.ID {
				return nil, errors.New("PLUGIN_COMMAND_CONFLICT")
			}
			owners[direct] = plugin
		}
	}
	return owners, nil
}

// OwnsCLICommand rechecks the selected namespace after acquiring its exact
// manifest version. Command options and later path components are passed through.
func (m Manifest) OwnsCLICommand(namespace, direct string) bool {
	if m.Kind != "cli" || m.Command != namespace {
		return false
	}
	for _, command := range m.Commands {
		if directCommandNamespace(command.Name) == direct {
			return true
		}
	}
	return false
}
