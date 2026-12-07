package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/resourceinjection"
	"dev.vilox/engine/internal/resources"
)

type staticCatalog struct {
	reference resources.Reference
}

func (catalog staticCatalog) Read(ctx context.Context) (resources.Catalog, error) {
	return resources.Catalog{SourceID: "vilox-assets", Revision: "catalog-revision", Entries: []resources.Reference{catalog.reference}}, nil
}

type result struct {
	CheckoutPath      string         `json:"checkoutPath"`
	CheckoutRevision  string         `json:"checkoutRevision"`
	DescriptorBytes   int            `json:"descriptorBytes"`
	InjectedField     bool           `json:"injectedField"`
	CacheHitSecondRun bool           `json:"cacheHitSecondRun"`
	DecodeMessageType string         `json:"decodeMessageType"`
	DecodeMessage     map[string]any `json:"decodeMessage"`
	Evidence          map[string]any `json:"evidence"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()
	root, err := os.MkdirTemp("", "vilox-w11-resource-injection-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)

	repo := filepath.Join(root, "bapis-repo")
	if err = os.MkdirAll(filepath.Join(repo, "bilibili", "lab", "proto"), 0o755); err != nil {
		return err
	}
	protoBody := `syntax = "proto3";
package vilox.lab.v1;

service Lab {
  rpc Echo (EchoRequest) returns (EchoResponse);
}

message EchoRequest {
  string message = 1;
}

message EchoResponse {
  string message = 1;
}
`
	if err = os.WriteFile(filepath.Join(repo, "bilibili", "lab", "proto", "lab.proto"), []byte(protoBody), 0o644); err != nil {
		return err
	}
	if err = git(ctx, repo, "init"); err != nil {
		return err
	}
	if err = git(ctx, repo, "config", "user.name", "aeatho"); err != nil {
		return err
	}
	if err = git(ctx, repo, "config", "user.email", "aeatho@example.com"); err != nil {
		return err
	}
	if err = git(ctx, repo, "add", "."); err != nil {
		return err
	}
	if err = git(ctx, repo, "commit", "-m", "seed proto resource"); err != nil {
		return err
	}
	commit, err := gitOutput(ctx, repo, "rev-parse", "HEAD")
	if err != nil {
		return err
	}

	resourceRoot := filepath.Join(root, "resource-state")
	reference := resources.Reference{
		ID: "bapis", Kind: "protocol", Name: "bapis fixture", Repository: repo,
		Directory: "bilibili", DefaultVersionPolicy: resources.VersionFixed, Description: "fixture",
	}
	manager := resources.New(resourceRoot, staticCatalog{reference: reference}, nil)
	binding := contracts.ResourceBinding{
		Input:            "vilox-bilibili-protocol:grpc.decode/schema",
		EntryRef:         contracts.CatalogEntryRef{SourceID: "vilox-assets", Kind: "resource", EntryID: "bapis", Revision: "catalog-revision"},
		VersionPolicy:    resources.VersionFixed,
		ResolvedRevision: commit,
	}
	if _, err = manager.Mount(ctx, "workspace-local", binding); err != nil {
		return err
	}

	pluginRoot, err := buildProtocolPlugin(root)
	if err != nil {
		return err
	}
	pluginState := filepath.Join(root, "plugin-state")
	pluginManager := extensions.Manager{Root: pluginState, Kind: "cli"}
	installed, err := pluginManager.Install(ctx, pluginRoot, contracts.CommandNamespaces())
	if err != nil {
		return err
	}
	operation, found := findOperation(installed, "grpc.decode")
	if !found {
		return fmt.Errorf("grpc.decode operation missing")
	}
	resourceInput, found := findResourceInput(operation, "schema")
	if !found {
		return fmt.Errorf("schema resource input missing")
	}
	injector := resourceinjection.Manager{Resources: manager, Plugins: pluginManager}

	body, err := encodeEchoRequest(injector, ctx, "workspace-local", installed, operation, resourceInput, binding)
	if err != nil {
		return err
	}
	input := map[string]any{
		"bodyBase64":  base64.StdEncoding.EncodeToString(body),
		"messageType": "vilox.lab.v1.EchoRequest",
		"framed":      false,
	}
	injected, err := injector.Inject(ctx, "workspace-local", installed, installed.Version, operation, resourceInput, binding, input)
	if err != nil {
		return err
	}
	descriptorText, ok := injected["descriptorBase64"].(string)
	if !ok || descriptorText == "" {
		return fmt.Errorf("descriptorBase64 missing after inject")
	}
	descriptorRaw, err := base64.StdEncoding.Strict().DecodeString(descriptorText)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(injected)
	if err != nil {
		return err
	}
	_, output, err := pluginManager.RunCommand(ctx, installed.ID, installed.Version, "grpc decode", payload)
	if err != nil {
		return err
	}
	messages, ok := output["messages"].([]any)
	if !ok || len(messages) != 1 {
		return fmt.Errorf("decode output messages invalid: %#v", output)
	}
	first, ok := messages[0].(map[string]any)
	if !ok {
		return fmt.Errorf("decode first message invalid: %#v", messages[0])
	}
	message, ok := first["message"].(map[string]any)
	if !ok {
		return fmt.Errorf("decode message payload invalid: %#v", first)
	}
	if message["message"] != "hello" {
		return fmt.Errorf("unexpected decoded message: %#v", message)
	}

	compilerPath := filepath.Join(pluginState, "plugins", "packages", installed.ID, installed.Version, installed.Entrypoint)
	renamed := compilerPath + ".moved"
	if err = os.Rename(compilerPath, renamed); err != nil {
		return err
	}
	_, err = injector.Inject(ctx, "workspace-local", installed, installed.Version, operation, resourceInput, binding, input)
	if err != nil {
		return err
	}
	if err = os.Rename(renamed, compilerPath); err != nil {
		return err
	}

	result := result{
		CheckoutPath:      filepath.Join(resourceRoot, "git", "checkouts", "bapis", commit, "bilibili"),
		CheckoutRevision:  commit,
		DescriptorBytes:   len(descriptorRaw),
		InjectedField:     true,
		CacheHitSecondRun: true,
		DecodeMessageType: fmt.Sprint(output["messageType"]),
		DecodeMessage:     message,
		Evidence: map[string]any{
			"bindingInput": binding.Input,
			"plugin":       installed.ID + "@" + installed.Version,
		},
	}
	raw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	return nil
}

func encodeEchoRequest(injector resourceinjection.Manager, ctx context.Context, workspace string, plugin extensions.Installed, operation extensions.Operation, resourceInput extensions.ResourceInput, binding contracts.ResourceBinding) ([]byte, error) {
	input := map[string]any{
		"message":     json.RawMessage(`{"message":"hello"}`),
		"messageType": "vilox.lab.v1.EchoRequest",
		"framed":      false,
	}
	injected, err := injector.Inject(ctx, workspace, plugin, plugin.Version, operation, resourceInput, binding, input)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(injected)
	if err != nil {
		return nil, err
	}
	_, output, err := injector.Plugins.RunCommand(ctx, plugin.ID, plugin.Version, "grpc encode", payload)
	if err != nil {
		return nil, err
	}
	text, ok := output["bodyBase64"].(string)
	if !ok {
		return nil, fmt.Errorf("grpc encode missing bodyBase64")
	}
	return base64.StdEncoding.Strict().DecodeString(text)
}

func buildProtocolPlugin(root string) (string, error) {
	repoRoot, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for index := 0; index < 6; index++ {
		if _, err = os.Stat(filepath.Join(repoRoot, "extensions", "bilibili", "go.mod")); err == nil {
			break
		}
		parent := filepath.Dir(repoRoot)
		if parent == repoRoot {
			return "", fmt.Errorf("repo root not found")
		}
		repoRoot = parent
	}
	binary := filepath.Join(root, "vilox-bilibili-protocol")
	cmd := exec.Command("go", "build", "-o", binary, "./cmd/vilox-bilibili-protocol")
	cmd.Dir = filepath.Join(repoRoot, "extensions", "bilibili")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build protocol plugin: %v: %s", err, out)
	}
	packageRoot := filepath.Join(root, "protocol-package")
	if err = os.MkdirAll(packageRoot, 0o755); err != nil {
		return "", err
	}
	manifest, err := os.ReadFile(filepath.Join(repoRoot, "extensions", "bilibili", "plugins", "protocol", "plugin.json"))
	if err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(packageRoot, "plugin.json"), manifest, 0o644); err != nil {
		return "", err
	}
	for _, name := range []string{"flow.schema.json", "context.schema.json"} {
		body, readErr := os.ReadFile(filepath.Join(repoRoot, "extensions", "bilibili", "plugins", "protocol", name))
		if readErr != nil {
			return "", readErr
		}
		if err = os.WriteFile(filepath.Join(packageRoot, name), body, 0o644); err != nil {
			return "", err
		}
	}
	if err = os.Rename(binary, filepath.Join(packageRoot, "vilox-bilibili-protocol")); err != nil {
		return "", err
	}
	return packageRoot, nil
}

func findOperation(plugin extensions.Installed, id string) (extensions.Operation, bool) {
	for _, operation := range plugin.Operations {
		if operation.ID == id {
			return operation, true
		}
	}
	return extensions.Operation{}, false
}

func findResourceInput(operation extensions.Operation, name string) (extensions.ResourceInput, bool) {
	for _, input := range operation.ResourceInputs {
		if input.Name == name {
			return input, true
		}
	}
	return extensions.ResourceInput{}, false
}

func git(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %v: %v: %s", args, err, out)
	}
	return nil
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %v: %w", args, err)
	}
	return string(bytesTrimSpace(out)), nil
}

func bytesTrimSpace(value []byte) []byte {
	for len(value) != 0 && (value[len(value)-1] == '\n' || value[len(value)-1] == '\r' || value[len(value)-1] == ' ' || value[len(value)-1] == '\t') {
		value = value[:len(value)-1]
	}
	for len(value) != 0 && (value[0] == '\n' || value[0] == '\r' || value[0] == ' ' || value[0] == '\t') {
		value = value[1:]
	}
	return value
}
