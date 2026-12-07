package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"dev.vilox/engine/internal/extensions"
)

type evidence struct {
	Source                         string                                 `json:"source"`
	CodexRoot                      string                                 `json:"codexRoot"`
	Link                           string                                 `json:"link"`
	LinkSource                     string                                 `json:"linkSource"`
	SkillReadable                  bool                                   `json:"skillReadable"`
	SkillDigest                    string                                 `json:"skillDigest"`
	CodexHost                      extensions.AgentPackageHostState       `json:"codexHost"`
	CodexComponentStates           []extensions.AgentPackageComponentHost `json:"codexComponentStates"`
	ComponentClassificationSources []string                               `json:"componentClassificationSources"`
	CodexUnsupportedComponents     []classifiedComponent                  `json:"codexUnsupportedComponents"`
	Removed                        bool                                   `json:"removed"`
}

type classifiedComponent struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

func main() {
	if err := run(); err != nil {
		panic(err)
	}
}

func run() error {
	source := "/Users/aeatho/Documents/Codex/2026-12-06/vilox-bilibili-gradair-worktree-users-aeatho/work/marketplace/business-ad/plugins/spark-job-diagnose"
	library, err := os.MkdirTemp("", "vilox-w11c-agentpkg-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(library)
	claudeRoot := filepath.Join(library, "claude")
	userHome, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	codexHome := filepath.Join(userHome, ".codex")
	target := filepath.Join(codexHome, "skills", "spark-job-diagnose")
	if _, err = os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return errors.New("verification target already exists")
		}
		return err
	}
	defer os.Remove(target)

	manager := extensions.AgentPackageManager{Root: library}
	installation, err := manager.Install(context.Background(), source, extensions.AgentPackageInstallOptions{
		SourceID:        "business-ad-w11c",
		EntryID:         "spark-job-diagnose",
		Revision:        "verify-20261207",
		ClaudeConfigDir: claudeRoot,
		CodexHome:       codexHome,
	})
	if err != nil {
		return err
	}
	linkInfo, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if linkInfo.Mode()&os.ModeSymlink == 0 {
		return errors.New("verification target is not a symlink")
	}
	linkSource, err := os.Readlink(target)
	if err != nil {
		return err
	}
	skillPath := filepath.Join(target, "SKILL.md")
	body, err := os.ReadFile(skillPath)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(body)
	result := evidence{
		Source:        source,
		CodexRoot:     installation.CodexRoot,
		Link:          target,
		LinkSource:    linkSource,
		SkillReadable: len(body) != 0,
		SkillDigest:   hex.EncodeToString(digest[:]),
	}
	for _, host := range installation.Hosts {
		if host.Host == extensions.AgentHostCodex {
			result.CodexHost = host
		}
	}
	for _, component := range installation.Components {
		for _, host := range component.Hosts {
			if host.Host == extensions.AgentHostCodex {
				result.CodexComponentStates = append(result.CodexComponentStates, host)
			}
		}
	}
	classificationSources := []string{
		"/Users/aeatho/Documents/Codex/2026-12-06/vilox-bilibili-gradair-worktree-users-aeatho/work/marketplace/business-ad/plugins/fugue-be",
		"/Users/aeatho/Documents/Codex/2026-12-06/vilox-bilibili-gradair-worktree-users-aeatho/work/marketplace/business-ad/plugins/business-cli",
	}
	result.ComponentClassificationSources = classificationSources
	for _, classificationSource := range classificationSources {
		classification, err := extensions.ParseAgentPackage(classificationSource)
		if err != nil {
			return err
		}
		for _, component := range classification.Components {
			for _, host := range component.Hosts {
				if host.Host == extensions.AgentHostCodex && host.Status == extensions.AgentComponentUnsupported {
					result.CodexUnsupportedComponents = append(result.CodexUnsupportedComponents, classifiedComponent{
						Kind:   component.Kind,
						Name:   component.Name,
						Status: host.Status,
						Reason: host.Reason,
					})
				}
			}
		}
	}
	if err = os.Remove(target); err != nil {
		return err
	}
	if _, err = os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return errors.New("verification target was not removed")
	}
	result.Removed = true
	encoded, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(encoded))
	return nil
}
