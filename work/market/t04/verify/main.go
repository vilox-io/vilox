package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"dev.vilox/engine/internal/extensions"
)

type verification struct {
	Layout         extensions.AgentPackageLayout           `json:"layout"`
	FawkesLayout   extensions.AgentPackageLayout           `json:"fawkesLayout"`
	BusinessLayout extensions.AgentPackageLayout           `json:"businessLayout"`
	InferredLayout extensions.AgentPackageLayout           `json:"inferredLayout"`
	Installation   extensions.AgentPackageInstallation     `json:"installation"`
	Reused         extensions.AgentPackageInstallation     `json:"reused"`
	Listed         []extensions.AgentPackageInstallation   `json:"listed"`
	Dependencies   extensions.AgentPackageDependencyReport `json:"dependencies"`
	CLIAfterLink   string                                  `json:"cliAfterLink"`
}

func main() {
	root, err := os.Getwd()
	must(err)
	source := filepath.Join(root, "../../t03/src-business-ad/plugins/llmwiki")
	library := filepath.Join(root, "library")
	workspace := filepath.Join(root, "workspace")
	home := filepath.Join(root, "home")
	must(os.MkdirAll(workspace, 0700))
	must(os.MkdirAll(home, 0700))

	layout, err := extensions.ParseAgentPackage(source)
	must(err)
	fawkesLayout, err := extensions.ParseAgentPackage(filepath.Join(root, "../../t03/src-personal/plugins/fawkes-mobile-installer"))
	must(err)
	businessLayout, err := extensions.ParseAgentPackage(filepath.Join(root, "../../t03/src-business-ad/plugins/business-cli"))
	must(err)
	inferredLayout, err := extensions.ParseAgentPackage(filepath.Join(root, "../../t03/src-business-ad/plugins/spark-job-diagnose"))
	must(err)
	manager := extensions.AgentPackageManager{Root: library}
	options := extensions.AgentPackageInstallOptions{
		SourceID:  "business-ad",
		EntryID:   "llmwiki",
		Revision:  "66af1893e84a7d2704f30ddb5d5754ee696afdfb",
		Workspace: workspace,
	}
	installation, err := manager.Install(context.Background(), source, options)
	must(err)
	must(os.Remove(filepath.Join(workspace, ".claude", "skills", "llmwiki-query")))
	reused, err := manager.Install(context.Background(), source, options)
	must(err)
	listed, err := manager.List()
	must(err)
	dependencies, err := extensions.CheckAgentPackageDependencies(context.Background(), installation.Directory, extensions.AgentPackageDependencyOptions{
		Environment: map[string]string{},
		HomeDir:     home,
	})
	must(err)
	linkedSkill, err := filepath.EvalSymlinks(filepath.Join(workspace, ".claude", "skills", "llmwiki-query"))
	must(err)
	cliPath := filepath.Clean(filepath.Join(linkedSkill, "..", "..", "cli", "knowledge.js"))
	info, err := os.Stat(cliPath)
	must(err)
	if !info.Mode().IsRegular() {
		must(fmt.Errorf("CLI is not regular: %s", cliPath))
	}
	result := verification{
		Layout:         layout,
		FawkesLayout:   fawkesLayout,
		BusinessLayout: businessLayout,
		InferredLayout: inferredLayout,
		Installation:   installation,
		Reused:         reused,
		Listed:         listed,
		Dependencies:   dependencies,
		CLIAfterLink:   cliPath,
	}
	body, err := json.MarshalIndent(result, "", "  ")
	must(err)
	fmt.Println(string(body))
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
