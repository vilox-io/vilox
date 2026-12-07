package extensions

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type agentLink struct {
	Host          string
	Kind          string
	ComponentPath string
	Source        string
	Target        string
}

func agentClaudeRoot(options AgentPackageInstallOptions) (string, string, error) {
	if options.ClaudeConfigDir != "" {
		root := options.ClaudeConfigDir
		if !filepath.IsAbs(root) {
			return "", "", errors.New("AGENT_PACKAGE_CLAUDE_ROOT_INVALID")
		}
		scope := "user"
		if options.Workspace != "" {
			scope = "project"
		}
		return filepath.Clean(root), scope, nil
	}
	if options.Workspace != "" {
		workspace, err := filepath.Abs(options.Workspace)
		if err != nil {
			return "", "", err
		}
		return filepath.Join(workspace, ".claude"), "project", nil
	}
	if root := os.Getenv("CLAUDE_CONFIG_DIR"); root != "" {
		if !filepath.IsAbs(root) {
			return "", "", errors.New("AGENT_PACKAGE_CLAUDE_ROOT_INVALID")
		}
		return filepath.Clean(root), "user", nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	return filepath.Join(home, ".claude"), "user", nil
}

func agentClaudeLinks(layout AgentPackageLayout, source AgentPackageSourceRef, installedRoot, claudeRoot string) ([]agentLink, error) {
	if !filepath.IsAbs(installedRoot) || !filepath.IsAbs(claudeRoot) {
		return nil, errors.New("AGENT_PACKAGE_CLAUDE_PATH_INVALID")
	}
	links := []agentLink{}
	for _, component := range layout.Components {
		available := false
		for _, host := range component.Hosts {
			if host.Host == AgentHostClaudeCode && host.Available {
				available = true
				break
			}
		}
		if !available || component.Kind == AgentComponentCLI || component.Kind == AgentComponentHook || component.Kind == AgentComponentMCP {
			continue
		}
		if !validAgentProjectionName(component.Name) {
			return nil, errors.New("AGENT_PACKAGE_COMPONENT_NAME_INVALID")
		}
		sourcePath := filepath.Join(installedRoot, filepath.FromSlash(component.Path))
		target := ""
		switch component.Kind {
		case AgentComponentSkill:
			sourcePath = filepath.Dir(sourcePath)
			target = filepath.Join(claudeRoot, "skills", component.Name)
		case AgentComponentCommand:
			relative := agentProjectionRelative(component.Path, "commands")
			target = filepath.Join(claudeRoot, "commands", source.EntryID, filepath.FromSlash(relative))
		case AgentComponentAgent:
			target = filepath.Join(claudeRoot, "agents", component.Name+".md")
		default:
			continue
		}
		links = append(links, agentLink{
			Host:          AgentHostClaudeCode,
			Kind:          component.Kind,
			ComponentPath: component.Path,
			Source:        sourcePath,
			Target:        target,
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

func validAgentProjectionName(name string) bool {
	return name != "" && name == strings.TrimSpace(name) && !strings.ContainsAny(name, "/\\\x00\r\n")
}

func agentProjectionRelative(path, prefix string) string {
	path = filepath.ToSlash(path)
	for _, root := range []string{prefix, "src/" + prefix, "opencode/" + prefix, ".claude/" + prefix} {
		path = strings.TrimPrefix(path, root+"/")
	}
	if path == "" || strings.HasPrefix(path, "../") || strings.Contains(path, "/../") {
		return filepath.Base(filepath.FromSlash(path))
	}
	return path
}

func preflightAgentLinks(links []agentLink) error {
	for _, link := range links {
		info, err := os.Lstat(link.Target)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return errors.New("AGENT_PACKAGE_HOST_PATH_CONFLICT")
		}
		target, err := os.Readlink(link.Target)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(link.Target), target)
		}
		if filepath.Clean(target) != filepath.Clean(link.Source) {
			return errors.New("AGENT_PACKAGE_HOST_PATH_CONFLICT")
		}
	}
	return nil
}

func createAgentLinks(links []agentLink) ([]string, error) {
	created := []string{}
	for _, link := range links {
		if err := os.MkdirAll(filepath.Dir(link.Target), 0700); err != nil {
			return created, err
		}
		info, err := os.Lstat(link.Target)
		if err == nil {
			if info.Mode()&os.ModeSymlink == 0 {
				return created, errors.New("AGENT_PACKAGE_HOST_PATH_CONFLICT")
			}
			current, err := os.Readlink(link.Target)
			if err != nil {
				return created, err
			}
			if !filepath.IsAbs(current) {
				current = filepath.Join(filepath.Dir(link.Target), current)
			}
			if filepath.Clean(current) == filepath.Clean(link.Source) {
				continue
			}
			return created, errors.New("AGENT_PACKAGE_HOST_PATH_CONFLICT")
		}
		if !errors.Is(err, os.ErrNotExist) {
			return created, err
		}
		if err = os.Symlink(link.Source, link.Target); err != nil {
			return created, err
		}
		created = append(created, link.Target)
	}
	return created, nil
}

func removeAgentLinks(links []string) {
	for index := len(links) - 1; index >= 0; index-- {
		_ = os.Remove(links[index])
	}
}

func removeOwnedAgentLinks(links []agentLink) ([]string, error) {
	removed := []string{}
	for _, link := range links {
		info, err := os.Lstat(link.Target)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return removed, err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return removed, errors.New("AGENT_PACKAGE_HOST_PATH_CONFLICT")
		}
		current, err := os.Readlink(link.Target)
		if err != nil {
			return removed, err
		}
		if !filepath.IsAbs(current) {
			current = filepath.Join(filepath.Dir(link.Target), current)
		}
		if filepath.Clean(current) != filepath.Clean(link.Source) {
			return removed, errors.New("AGENT_PACKAGE_HOST_PATH_CONFLICT")
		}
		if err = os.Remove(link.Target); err != nil {
			return removed, err
		}
		removed = append(removed, link.Target)
	}
	return removed, nil
}

func agentLinksPresent(links []agentLink) bool {
	if len(links) == 0 {
		return false
	}
	for _, link := range links {
		info, err := os.Lstat(link.Target)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			return false
		}
		target, err := os.Readlink(link.Target)
		if err != nil {
			return false
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(link.Target), target)
		}
		if filepath.Clean(target) != filepath.Clean(link.Source) {
			return false
		}
	}
	return true
}
