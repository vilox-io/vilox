package extensions

import (
	"errors"
	"os"
	"path/filepath"
)

func agentCodexHome(options AgentPackageInstallOptions) (string, bool, error) {
	home := options.CodexHome
	if home == "" {
		home = os.Getenv("CODEX_HOME")
	}
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", false, err
		}
		home = filepath.Join(userHome, ".codex")
	}
	absolute, err := filepath.Abs(home)
	if err != nil {
		return "", false, err
	}
	info, err := os.Stat(absolute)
	if errors.Is(err, os.ErrNotExist) {
		return filepath.Clean(absolute), false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.IsDir() {
		return "", false, errors.New("AGENT_PACKAGE_CODEX_ROOT_INVALID")
	}
	return filepath.Clean(absolute), true, nil
}

func agentCodexLinks(layout AgentPackageLayout, installedRoot, codexRoot string) ([]agentLink, error) {
	if codexRoot == "" {
		return nil, nil
	}
	if !filepath.IsAbs(installedRoot) || !filepath.IsAbs(codexRoot) {
		return nil, errors.New("AGENT_PACKAGE_CODEX_PATH_INVALID")
	}
	links := []agentLink{}
	for _, component := range layout.Components {
		if component.Kind != AgentComponentSkill {
			continue
		}
		available := false
		for _, host := range component.Hosts {
			if host.Host == AgentHostCodex && host.Available {
				available = true
				break
			}
		}
		if !available {
			continue
		}
		if !validAgentProjectionName(component.Name) {
			return nil, errors.New("AGENT_PACKAGE_COMPONENT_NAME_INVALID")
		}
		sourcePath := filepath.Dir(filepath.Join(installedRoot, filepath.FromSlash(component.Path)))
		links = append(links, agentLink{
			Host:          AgentHostCodex,
			Kind:          component.Kind,
			ComponentPath: component.Path,
			Source:        sourcePath,
			Target:        filepath.Join(codexRoot, "skills", component.Name),
		})
	}
	seenTargets := map[string]string{}
	for _, link := range links {
		if source, ok := seenTargets[link.Target]; ok && source != link.Source {
			return nil, errors.New("AGENT_PACKAGE_HOST_PATH_CONFLICT")
		}
		seenTargets[link.Target] = link.Source
	}
	return links, nil
}
