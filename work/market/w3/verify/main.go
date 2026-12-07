package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"dev.vilox/engine/internal/extensions"
)

type verification struct {
	RunRoot        string                                  `json:"runRoot"`
	SourceRoot     string                                  `json:"sourceRoot"`
	SourceRevision string                                  `json:"sourceRevision"`
	Layout         extensions.AgentPackageLayout           `json:"layout"`
	BusinessLayout extensions.AgentPackageLayout           `json:"businessLayout"`
	Installation   extensions.AgentPackageInstallation     `json:"installation"`
	Mounted        extensions.AgentPackageInstallation     `json:"mounted"`
	Business       extensions.AgentPackageInstallation     `json:"business"`
	Listed         []extensions.AgentPackageInstallation   `json:"listed"`
	Dependencies   extensions.AgentPackageDependencyReport `json:"dependencies"`
	UpgradeProbe   string                                  `json:"upgradeProbe"`
	SkillLink      string                                  `json:"skillLink"`
	SkillTarget    string                                  `json:"skillTarget"`
	CommandLink    string                                  `json:"commandLink"`
	CommandTarget  string                                  `json:"commandTarget"`
}

func main() {
	verifyRoot, err := os.Getwd()
	must(err)
	repository := filepath.Clean(filepath.Join(verifyRoot, "../../../.."))
	runRoot, err := os.MkdirTemp(verifyRoot, "run-")
	must(err)
	sourceRoot := filepath.Join(repository, "work/market/t03/src-business-ad/plugins/llmwiki")
	businessRoot := filepath.Join(repository, "work/market/t03/src-business-ad/plugins/business-cli")
	workspace := filepath.Join(runRoot, "workspace")
	home := filepath.Join(runRoot, "home")
	must(os.MkdirAll(workspace, 0700))
	must(os.MkdirAll(home, 0700))
	sourceRevision := gitRevision(filepath.Join(repository, "work/market/t03/src-business-ad"))

	layout, err := extensions.ParseAgentPackage(sourceRoot)
	must(err)
	businessLayout, err := extensions.ParseAgentPackage(businessRoot)
	must(err)
	manager := extensions.AgentPackageManager{Root: filepath.Join(runRoot, "library")}
	installation, err := manager.Install(context.Background(), sourceRoot, extensions.AgentPackageInstallOptions{
		SourceID:  "business-ad-skills",
		EntryID:   "llmwiki",
		Revision:  sourceRevision,
		Workspace: workspace,
	})
	must(err)
	mounted, err := manager.Install(context.Background(), sourceRoot, extensions.AgentPackageInstallOptions{
		SourceID:  "business-ad-skills",
		EntryID:   "llmwiki",
		Revision:  sourceRevision,
		Workspace: workspace,
	})
	must(err)
	_, upgradeErr := manager.Install(context.Background(), sourceRoot, extensions.AgentPackageInstallOptions{
		SourceID:  "business-ad-skills",
		EntryID:   "llmwiki",
		Revision:  "66af1893e84a7d2704f30ddb5d5754ee696afdfc",
		Workspace: workspace,
	})
	if upgradeErr == nil {
		must(fmt.Errorf("revision change unexpectedly bypassed the single-record registry"))
	}
	business, err := manager.Install(context.Background(), businessRoot, extensions.AgentPackageInstallOptions{
		SourceID:  "business-ad-skills",
		EntryID:   "business-cli",
		Revision:  sourceRevision,
		Workspace: workspace,
	})
	must(err)
	listed, err := manager.List()
	must(err)
	dependencies, err := extensions.CheckAgentPackageDependencies(context.Background(), installation.Directory, extensions.AgentPackageDependencyOptions{
		Environment: map[string]string{},
		HomeDir:     home,
	})
	must(err)

	skillLink := filepath.Join(workspace, ".claude", "skills", "llmwiki-query")
	skillTarget, err := filepath.EvalSymlinks(skillLink)
	must(err)
	expectedSkillTarget := filepath.Join(installation.Directory, "skills", "llmwiki-query")
	if filepath.Clean(skillTarget) != filepath.Clean(expectedSkillTarget) {
		must(fmt.Errorf("skill link resolves to %s, want %s", skillTarget, expectedSkillTarget))
	}
	mustSymlink(skillLink)

	commandLink := filepath.Join(workspace, ".claude", "commands", "business-cli", "mule-cleanup.md")
	commandTarget, err := filepath.EvalSymlinks(commandLink)
	must(err)
	expectedCommandTarget := filepath.Join(business.Directory, "commands", "mule-cleanup.md")
	if filepath.Clean(commandTarget) != filepath.Clean(expectedCommandTarget) {
		must(fmt.Errorf("command link resolves to %s, want %s", commandTarget, expectedCommandTarget))
	}
	mustSymlink(commandLink)

	result := verification{
		RunRoot:        runRoot,
		SourceRoot:     sourceRoot,
		SourceRevision: sourceRevision,
		Layout:         layout,
		BusinessLayout: businessLayout,
		Installation:   installation,
		Mounted:        mounted,
		Business:       business,
		Listed:         listed,
		Dependencies:   dependencies,
		UpgradeProbe:   upgradeErr.Error(),
		SkillLink:      skillLink,
		SkillTarget:    skillTarget,
		CommandLink:    commandLink,
		CommandTarget:  commandTarget,
	}
	body, err := json.MarshalIndent(result, "", "  ")
	must(err)
	fmt.Println(string(body))
}

func gitRevision(directory string) string {
	output, err := exec.Command("git", "-C", directory, "rev-parse", "HEAD").Output()
	must(err)
	return strings.TrimSpace(string(output))
}

func mustSymlink(path string) {
	info, err := os.Lstat(path)
	must(err)
	if info.Mode()&os.ModeSymlink == 0 {
		must(fmt.Errorf("%s is not a symbolic link", path))
	}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
