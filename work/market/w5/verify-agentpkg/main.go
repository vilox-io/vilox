package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"dev.vilox/engine/internal/extensions"
)

type scenario struct {
	Name               string                              `json:"name"`
	First              extensions.AgentPackageInstallation `json:"first"`
	CrossWorkspace     extensions.AgentPackageInstallation `json:"crossWorkspace"`
	UpgradeWorkspace   extensions.AgentPackageInstallation `json:"upgradeWorkspace"`
	SecondWorkspace    extensions.AgentPackageInstallation `json:"secondWorkspace"`
	SharedDirectory    bool                                `json:"sharedDirectory"`
	OldKeptWhileUsed   bool                                `json:"oldKeptWhileUsed"`
	OldRemovedAtEnd    bool                                `json:"oldRemovedAtEnd"`
	FirstLinkTarget    string                              `json:"firstLinkTarget"`
	UpgradedLinkTarget string                              `json:"upgradedLinkTarget"`
	InterimRegistry    json.RawMessage                     `json:"interimRegistry"`
}

type verification struct {
	RunRoot      string                                `json:"runRoot"`
	Library      string                                `json:"library"`
	LLMWiki      scenario                              `json:"llmwiki"`
	Business     scenario                              `json:"businessCli"`
	Registry     json.RawMessage                       `json:"registry"`
	Listed       []extensions.AgentPackageInstallation `json:"listed"`
	LegacyListed []extensions.AgentPackageInstallation `json:"legacyListed"`
}

func main() {
	verifyRoot, err := os.Getwd()
	must(err)
	repository := filepath.Clean(filepath.Join(verifyRoot, "../../../.."))
	runRoot, err := os.MkdirTemp(verifyRoot, "run-")
	must(err)
	library := filepath.Join(runRoot, "library")
	workspaceA := filepath.Join(runRoot, "workspace-a")
	workspaceB := filepath.Join(runRoot, "workspace-b")
	must(os.MkdirAll(workspaceA, 0700))
	must(os.MkdirAll(workspaceB, 0700))
	manager := extensions.AgentPackageManager{Root: library}
	llmWikiSource := filepath.Join(repository, "work/market/t03/src-business-ad/plugins/llmwiki")
	businessSource := filepath.Join(repository, "work/market/t03/src-business-ad/plugins/business-cli")
	revisionA := "66af1893e84a7d2704f30ddb5d5754ee696afdfb"
	revisionB := "66af1893e84a7d2704f30ddb5d5754ee696afdfc"

	llmWiki := runScenario(
		manager,
		"business-ad-skills",
		"llmwiki",
		llmWikiSource,
		filepath.Join(".claude", "skills", "llmwiki-query"),
		revisionA,
		revisionB,
		workspaceA,
		workspaceB,
	)
	business := runScenario(
		manager,
		"business-ad-skills",
		"business-cli",
		businessSource,
		filepath.Join(".claude", "commands", "business-cli", "mule-cleanup.md"),
		revisionA,
		revisionB,
		workspaceA,
		workspaceB,
	)
	listed, err := manager.List()
	must(err)
	legacyListed, err := (extensions.AgentPackageManager{
		Root: filepath.Join(repository, "work/market/w3/verify/run-657868601/library"),
	}).List()
	must(err)
	registry, err := os.ReadFile(filepath.Join(library, "agent-packages", "installed.json"))
	must(err)
	result := verification{
		RunRoot: runRoot, Library: library, LLMWiki: llmWiki, Business: business,
		Registry: registry, Listed: listed, LegacyListed: legacyListed,
	}
	body, err := json.MarshalIndent(result, "", "  ")
	must(err)
	fmt.Println(string(body))
}

func runScenario(
	manager extensions.AgentPackageManager,
	sourceID string,
	entryID string,
	source string,
	linkRelative string,
	revisionA string,
	revisionB string,
	workspaceA string,
	workspaceB string,
) scenario {
	first, err := manager.Install(context.Background(), source, extensions.AgentPackageInstallOptions{
		SourceID: sourceID, EntryID: entryID, Revision: revisionA, Workspace: workspaceA,
	})
	must(err)
	crossWorkspace, err := manager.Install(context.Background(), source, extensions.AgentPackageInstallOptions{
		SourceID: sourceID, EntryID: entryID, Revision: revisionA, Workspace: workspaceB,
	})
	must(err)
	if first.Directory != crossWorkspace.Directory {
		must(fmt.Errorf("%s revision A copied into two workspace directories", entryID))
	}
	firstLink := linkedTarget(filepath.Join(workspaceA, linkRelative))
	upgradeWorkspace, err := manager.Install(context.Background(), source, extensions.AgentPackageInstallOptions{
		SourceID: sourceID, EntryID: entryID, Revision: revisionB, Workspace: workspaceA,
	})
	must(err)
	oldInfo, err := os.Stat(first.Directory)
	must(err)
	oldKept := oldInfo.IsDir()
	upgradedLink := linkedTarget(filepath.Join(workspaceA, linkRelative))
	interimRegistry, err := os.ReadFile(filepath.Join(manager.Root, "agent-packages", "installed.json"))
	must(err)
	secondWorkspace, err := manager.Install(context.Background(), source, extensions.AgentPackageInstallOptions{
		SourceID: sourceID, EntryID: entryID, Revision: revisionB, Workspace: workspaceB,
	})
	must(err)
	_, err = os.Stat(first.Directory)
	if !errors.Is(err, os.ErrNotExist) {
		must(fmt.Errorf("%s revision A directory survived its final reference: %v", entryID, err))
	}
	return scenario{
		Name: entryID, First: first, CrossWorkspace: crossWorkspace,
		UpgradeWorkspace: upgradeWorkspace, SecondWorkspace: secondWorkspace,
		SharedDirectory:  first.Directory == crossWorkspace.Directory,
		OldKeptWhileUsed: oldKept,
		OldRemovedAtEnd:  errors.Is(err, os.ErrNotExist),
		FirstLinkTarget:  firstLink, UpgradedLinkTarget: upgradedLink,
		InterimRegistry: interimRegistry,
	}
}

func linkedTarget(path string) string {
	target, err := filepath.EvalSymlinks(path)
	must(err)
	return target
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
