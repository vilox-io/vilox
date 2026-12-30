package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// skillResources maps each advertised MCP resource URI to its file inside the
// bundled Vilox Skill. URIs never carry caller-supplied paths.
var skillResources = []struct {
	uri  string
	file string
	name string
}{
	{uri: "vilox://skill", file: "SKILL.md", name: "Vilox skill"},
	{uri: "vilox://skill/testing", file: "references/testing.md", name: "Vilox skill: testing"},
	{uri: "vilox://skill/devices", file: "references/devices.md", name: "Vilox skill: devices"},
	{uri: "vilox://skill/network", file: "references/network.md", name: "Vilox skill: network"},
	{uri: "vilox://skill/agent-access", file: "references/agent-access.md", name: "Vilox skill: agent access"},
}

// skillDir locates the skills/vilox directory shipped next to the Runtime
// that owns this binary: <runtime>/bin/vilox -> <runtime>/skills/vilox.
func skillDir() string {
	executable, err := os.Executable()
	if err != nil {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return ""
	}
	bin := filepath.Dir(resolved)
	if filepath.Base(bin) != "bin" {
		return ""
	}
	dir := filepath.Join(filepath.Dir(bin), "skills", "vilox")
	info, err := os.Stat(filepath.Join(dir, "SKILL.md"))
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return dir
}

func skillResourceFile(uri string) string {
	for _, resource := range skillResources {
		if resource.uri == uri {
			if dir := skillDir(); dir != "" {
				return filepath.Join(dir, resource.file)
			}
		}
	}
	return ""
}

func skillResourceList() []any {
	dir := skillDir()
	if dir == "" {
		return nil
	}
	resources := make([]any, 0, len(skillResources))
	for _, resource := range skillResources {
		info, err := os.Stat(filepath.Join(dir, resource.file))
		if err == nil && info.Mode().IsRegular() {
			resources = append(resources, map[string]any{
				"uri": resource.uri, "name": resource.name, "mimeType": "text/markdown",
			})
		}
	}
	return resources
}

func printSkillHelp(output io.Writer) {
	if file := skillResourceFile("vilox://skill"); file != "" {
		fmt.Fprintf(output, "Vilox Skill: %s\n", file)
	}
}
