package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/resources"
	"github.com/vilox-io/vilox/engine/internal/toolchain"
)

var localPluginIdentifier = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[.-][a-z0-9]+)*$`)
var localGoVersion = regexp.MustCompile(`^go([0-9]+)\.([0-9]+)(?:\.[0-9]+)?$`)
var localResourceVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?$`)

type localPluginManifest struct {
	SchemaVersion int    `json:"schemaVersion"`
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	Entrypoint    string `json:"entrypoint"`
}

func LocalPluginDirectoryInput(ctx context.Context, root string) (Input, error) {
	if !filepath.IsAbs(root) {
		return Input{}, errors.New("PUBLISH_LOCAL_PATH_INVALID")
	}
	root = filepath.Clean(root)
	info, err := os.Stat(root)
	if err != nil {
		return Input{}, fmt.Errorf("PUBLISH_LOCAL_PATH_INVALID: %w", err)
	}
	if !info.IsDir() {
		return Input{}, errors.New("PUBLISH_LOCAL_PATH_INVALID")
	}
	manifest, err := readLocalPluginManifest(root)
	if err != nil {
		return Input{}, err
	}
	if err = requireLocalVendor(root); err != nil {
		return Input{}, err
	}
	if err = buildLocalPlugin(ctx, root); err != nil {
		return Input{}, err
	}
	files, err := directoryFiles(root)
	if err != nil {
		return Input{}, err
	}
	return Input{
		Kind:    KindPlugin,
		EntryID: manifest.ID,
		Files:   files,
	}, nil
}

func readLocalPluginManifest(root string) (localPluginManifest, error) {
	file, err := os.Open(filepath.Join(root, "plugin.json"))
	if err != nil {
		return localPluginManifest{}, fmt.Errorf("PUBLISH_MANIFEST_INVALID: %w", err)
	}
	defer file.Close()
	var manifest localPluginManifest
	decoder := json.NewDecoder(file)
	if err = decoder.Decode(&manifest); err != nil {
		return localPluginManifest{}, fmt.Errorf("PUBLISH_MANIFEST_INVALID: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return localPluginManifest{}, errors.New("PUBLISH_MANIFEST_INVALID")
	}
	if manifest.SchemaVersion != 2 ||
		!localPluginIdentifier.MatchString(manifest.ID) ||
		manifest.Kind != "cli" ||
		!localRelativePath(manifest.Entrypoint) {
		return localPluginManifest{}, errors.New("PUBLISH_MANIFEST_INVALID")
	}
	return manifest, nil
}

// LocalResourceInput reads a first-publish resource from a local asset.json:
// either the file itself or a directory containing it. The validation is the
// resources package's own reference contract plus the catalog's version
// shape; the catalog's kind whitelist stays a scan-side admission concern of
// the extensions package, so no kind list is duplicated here.
func LocalResourceInput(root string) (Input, error) {
	if !filepath.IsAbs(root) {
		return Input{}, errors.New("PUBLISH_LOCAL_PATH_INVALID")
	}
	root = filepath.Clean(root)
	info, err := os.Stat(root)
	if err != nil {
		return Input{}, fmt.Errorf("PUBLISH_LOCAL_PATH_INVALID: %w", err)
	}
	file := root
	if info.IsDir() {
		file = filepath.Join(root, "asset.json")
		info, err = os.Stat(file)
		if err != nil {
			return Input{}, fmt.Errorf("PUBLISH_MANIFEST_INVALID: %w", err)
		}
	}
	if !info.Mode().IsRegular() || filepath.Base(file) != "asset.json" {
		return Input{}, errors.New("PUBLISH_LOCAL_PATH_INVALID")
	}
	body, err := os.ReadFile(file)
	if err != nil {
		return Input{}, fmt.Errorf("PUBLISH_MANIFEST_INVALID: %w", err)
	}
	reference, err := resources.DecodeReference(body)
	if err != nil {
		return Input{}, fmt.Errorf("PUBLISH_MANIFEST_INVALID: %w", err)
	}
	if !localResourceVersion.MatchString(reference.Version) {
		return Input{}, errors.New("PUBLISH_MANIFEST_INVALID: RESOURCE_VERSION_INVALID")
	}
	return Input{
		Kind:    KindResource,
		EntryID: reference.ID,
		Files:   []File{contentFile("asset.json", body)},
	}, nil
}

func localRelativePath(value string) bool {
	return value != "" &&
		value != "." &&
		!filepath.IsAbs(value) &&
		filepath.Clean(value) == value &&
		value != ".." &&
		!strings.HasPrefix(value, ".."+string(filepath.Separator)) &&
		!strings.ContainsAny(value, "\\\x00")
}

func requireLocalVendor(root string) error {
	info, err := os.Stat(filepath.Join(root, "vendor", "modules.txt"))
	if errors.Is(err, os.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return errors.New("PUBLISH_VENDOR_MISSING")
	}
	return err
}

func buildLocalPlugin(ctx context.Context, root string) error {
	goPath, err := findLocalGo(ctx)
	if err != nil {
		return err
	}
	buildOut, err := os.MkdirTemp("", "vilox-publish-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(buildOut)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, goPath, "build", "-o", buildOut, "./...")
	command.Dir = root
	command.Env = envvars.Merge(envvars.StripInternal(os.Environ()), map[string]string{
		"CGO_ENABLED": "0",
		"GOFLAGS":     "-mod=vendor",
		"GOPROXY":     "off",
		"GOTOOLCHAIN": "local",
		"GOWORK":      "off",
	}, nil)
	command.Stderr = &stderr
	err = command.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	tail := strings.TrimSpace(stderr.String())
	if len(tail) > 4096 {
		tail = tail[len(tail)-4096:]
	}
	if tail == "" {
		tail = err.Error()
	}
	return fmt.Errorf("PUBLISH_COMPILE_FAILED: %s", tail)
}

func findLocalGo(ctx context.Context) (string, error) {
	goPath, err := exec.LookPath("go")
	if err != nil {
		goPath, err = toolchain.ManagedGoPath()
		if err != nil {
			return "", localGoToolchainMissing()
		}
	}
	output, err := exec.CommandContext(ctx, goPath, "version").Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil || !supportedLocalGoVersion(strings.TrimSpace(string(output))) {
		return "", localGoToolchainMissing()
	}
	return goPath, nil
}

func supportedLocalGoVersion(output string) bool {
	for _, field := range strings.Fields(output) {
		match := localGoVersion.FindStringSubmatch(field)
		if match == nil {
			continue
		}
		major, majorErr := strconv.Atoi(match[1])
		minor, minorErr := strconv.Atoi(match[2])
		return majorErr == nil && minorErr == nil && (major > 1 || major == 1 && minor >= 21)
	}
	return false
}

func localGoToolchainMissing() error {
	return errors.New("PUBLISH_GO_TOOLCHAIN_MISSING: Go 1.21 or newer is required; run `vilox status --fix`")
}
