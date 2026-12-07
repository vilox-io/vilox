package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/casepkg"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/publish"
)

type output struct {
	FirstPreview  contracts.PublishPreview `json:"firstPreview"`
	FirstResult   contracts.PublishResult  `json:"firstResult"`
	FirstStatus   contracts.PublishResult  `json:"firstStatus"`
	UpdatePreview contracts.PublishPreview `json:"updatePreview"`
	UpdateResult  contracts.PublishResult  `json:"updateResult"`
	UpdateStatus  contracts.PublishResult  `json:"updateStatus"`
}

func main() {
	repository := flag.String("repo", "", "GitLab repository URL")
	statusReference := flag.String("status", "", "existing commit SHA or merge request IID")
	flag.Parse()
	if *repository == "" {
		fail(fmt.Errorf("PUBLISH_TARGET_REQUIRED"))
	}
	if *statusReference != "" {
		reference := statusReferenceValue(*statusReference)
		result, err := publish.Status(context.Background(), publish.Config{Repository: *repository, Branch: "main"}, reference)
		if err != nil {
			fail(err)
		}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(result.Contract); err != nil {
			fail(err)
		}
		return
	}
	if err := run(*repository); err != nil {
		fail(err)
	}
}

func run(repository string) error {
	ctx := context.Background()
	root, err := os.MkdirTemp("", "vilox-publish-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	firstInput, err := caseInput(root, "first")
	if err != nil {
		return err
	}
	config := publish.Config{Repository: repository, Branch: "main"}
	firstPreview, err := publish.PreviewPublish(ctx, config, firstInput)
	if err != nil {
		return err
	}
	firstResult, err := publish.Publish(ctx, config, firstPreview, firstInput)
	if err != nil {
		return err
	}
	reference := firstResult.Contract.MergeRequest
	if reference == "" {
		reference = firstResult.Contract.Commit
	}
	firstStatus, err := status(ctx, config, reference)
	if err != nil {
		return err
	}
	updateInput, err := caseInput(root, "update")
	if err != nil {
		return err
	}
	updatePreview, err := publish.PreviewPublish(ctx, config, updateInput)
	if err != nil {
		return err
	}
	updateResult, err := publish.Publish(ctx, config, updatePreview, updateInput)
	if err != nil {
		return err
	}
	reference = updateResult.Contract.MergeRequest
	if reference == "" {
		reference = updateResult.Contract.Commit
	}
	updateStatus, err := status(ctx, config, reference)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(output{
		FirstPreview:  firstPreview.Contract,
		FirstResult:   firstResult.Contract,
		FirstStatus:   firstStatus.Contract,
		UpdatePreview: updatePreview.Contract,
		UpdateResult:  updateResult.Contract,
		UpdateStatus:  updateStatus.Contract,
	})
}

func status(ctx context.Context, config publish.Config, reference string) (publish.Result, error) {
	return publish.Status(ctx, config, statusReferenceValue(reference))
}

func statusReferenceValue(value string) publish.StatusReference {
	raw := strings.TrimPrefix(value, "!")
	if iid, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return publish.StatusReference{MergeRequest: iid}
	}
	return publish.StatusReference{Commit: raw}
}

func caseInput(root, variant string) (publish.Input, error) {
	source := filepath.Join(root, variant)
	if err := os.MkdirAll(filepath.Join(source, "hello"), 0755); err != nil {
		return publish.Input{}, err
	}
	entry := "import { test } from \"@vilox/test\";\n\ntest(\"hello\", async () => {});\n"
	readme := "vilox publish verification " + variant + "\n"
	if err := os.WriteFile(filepath.Join(source, "hello", "hello.vilox.ts"), []byte(entry), 0644); err != nil {
		return publish.Input{}, err
	}
	if err := os.WriteFile(filepath.Join(source, "hello", "README.md"), []byte(readme), 0644); err != nil {
		return publish.Input{}, err
	}
	collection := casepkg.Collection{
		ID: "test",
		App: casepkg.App{
			ID:        "tv.danmaku.bili",
			Name:      "哔哩哔哩",
			Platforms: []string{"android"},
		},
		Entries: []string{"hello/hello.vilox.ts"},
		Files: []casepkg.CollectedFile{
			{Path: "hello/hello.vilox.ts", Target: "cases/test/hello/hello.vilox.ts", Kind: casepkg.KindCase, Source: filepath.Join(source, "hello", "hello.vilox.ts")},
			{Path: "hello/README.md", Target: "cases/test/hello/README.md", Kind: casepkg.KindData, Source: filepath.Join(source, "hello", "README.md")},
		},
	}
	result, err := casepkg.BuildPackage(collection, filepath.Join(root, "package-"+variant))
	if err != nil {
		return publish.Input{}, err
	}
	input, err := publish.CasePackageInput(result)
	if err != nil {
		return publish.Input{}, err
	}
	input.CommitMessage = "test: publish case " + variant
	input.TargetSource = contracts.CatalogSource{
		SourceID:     "vilox-cases-test",
		Kind:         "gitlab-cases",
		Repository:   "",
		Branch:       "main",
		ManifestPath: input.ManifestPath,
		Enabled:      true,
	}
	return input, nil
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
