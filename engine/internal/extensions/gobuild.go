package extensions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/localipc"
	"github.com/vilox-io/vilox/engine/internal/toolchain"
)

var goVersionPattern = regexp.MustCompile(`^go([0-9]+)\.([0-9]+)(?:\.[0-9]+)?$`)

func BuildGoPlugin(ctx context.Context, m Manager, sourceDir string, progress func(phase, detail string)) (string, error) {
	vendorModules := filepath.Join(sourceDir, "vendor", "modules.txt")
	info, err := os.Stat(vendorModules)
	if errors.Is(err, os.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return "", errors.New("PLUGIN_VENDOR_MISSING")
	}
	if err != nil {
		return "", err
	}

	goPath, goVersion, err := findGoForPlugin(ctx)
	if err != nil {
		return "", err
	}

	manifest, err := readGoBuildManifest(sourceDir)
	if err != nil {
		return "", err
	}

	cacheRoot := filepath.Join(m.Root, "plugin-build-cache")
	if err = localipc.SecureDir(cacheRoot); err != nil {
		return "", err
	}
	key := goBuildCacheKey(manifest, goVersion)
	cacheDir := filepath.Join(cacheRoot, key)
	entrypoint := filepath.FromSlash(manifest.Entrypoint)
	cachedBinary := filepath.Join(cacheDir, entrypoint)
	if executableRegular(cachedBinary) {
		return filepath.Join(cacheDir, "pkg"), nil
	}

	if _, statErr := os.Lstat(cacheDir); statErr == nil {
		if err = os.RemoveAll(cacheDir); err != nil {
			return "", err
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}

	staging, err := os.MkdirTemp(cacheRoot, ".build-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)

	binary := filepath.Join(staging, entrypoint)
	if err = localipc.SecureDir(filepath.Dir(binary)); err != nil {
		return "", err
	}
	if progress != nil {
		progress("compile", "go build")
	}
	if err = runGoBuild(ctx, goPath, sourceDir, binary); err != nil {
		return "", err
	}

	packageDir := filepath.Join(staging, "pkg")
	if err = localipc.SecureDir(packageDir); err != nil {
		return "", err
	}
	if err = copyBuildFile(filepath.Join(sourceDir, "plugin.json"), filepath.Join(packageDir, "plugin.json")); err != nil {
		return "", err
	}
	if err = copyBuildFile(binary, filepath.Join(packageDir, entrypoint)); err != nil {
		return "", err
	}
	if err = copyDecoderSchemas(sourceDir, packageDir, manifest); err != nil {
		return "", err
	}
	if _, err = ReadManifest(packageDir); err != nil {
		return "", err
	}
	if err = syncTree(staging); err != nil {
		return "", err
	}
	if err = os.Rename(staging, cacheDir); err != nil {
		return "", err
	}
	if err = syncDirectory(cacheRoot); err != nil {
		return "", err
	}
	return filepath.Join(cacheDir, "pkg"), nil
}

func readGoBuildManifest(sourceDir string) (Manifest, error) {
	var manifest Manifest
	file, err := os.Open(filepath.Join(sourceDir, "plugin.json"))
	if err != nil {
		return manifest, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("PLUGIN_MANIFEST_INVALID: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return Manifest{}, errors.New("PLUGIN_MANIFEST_INVALID")
	}
	if manifest.Kind != "cli" ||
		!identifier.MatchString(manifest.ID) ||
		!version.MatchString(manifest.Version) ||
		!RelativePath(manifest.Entrypoint) {
		return Manifest{}, errors.New("PLUGIN_MANIFEST_INVALID")
	}
	return manifest, nil
}

func findGoForPlugin(ctx context.Context) (string, string, error) {
	goPath, err := exec.LookPath("go")
	if err != nil {
		goPath, err = pathForManagedGo()
		if err != nil {
			return "", "", goToolchainMissing()
		}
	}
	output, err := exec.CommandContext(ctx, goPath, "version").Output()
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if err != nil {
		return "", "", goToolchainMissing()
	}
	versionText := strings.TrimSpace(string(output))
	if !supportedGoVersion(versionText) {
		return "", "", goToolchainMissing()
	}
	return goPath, versionText, nil
}

func pathForManagedGo() (string, error) {
	return toolchain.ManagedGoPath()
}

func supportedGoVersion(output string) bool {
	for _, field := range strings.Fields(output) {
		match := goVersionPattern.FindStringSubmatch(field)
		if match == nil {
			continue
		}
		major, majorErr := strconv.Atoi(match[1])
		minor, minorErr := strconv.Atoi(match[2])
		return majorErr == nil && minorErr == nil && (major > 1 || major == 1 && minor >= 21)
	}
	return false
}

func goToolchainMissing() error {
	return errors.New("PLUGIN_GO_TOOLCHAIN_MISSING: Go 1.21 or newer is required; run `vilox status --fix`")
}

func goBuildCacheKey(manifest Manifest, goVersion string) string {
	hash := sha256.New()
	for _, value := range []string{manifest.ID, manifest.Version, runtime.GOOS, runtime.GOARCH, goVersion} {
		_, _ = hash.Write([]byte(value))
		_, _ = hash.Write([]byte{0})
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func executableRegular(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

func runGoBuild(ctx context.Context, goPath, sourceDir, destination string) error {
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, goPath, "build", "-o", destination, ".")
	command.Dir = sourceDir
	command.Env = envvars.Merge(envvars.StripInternal(os.Environ()), map[string]string{
		"CGO_ENABLED": "0",
		"GOFLAGS":     "-mod=vendor",
	}, nil)
	command.Stderr = &stderr
	err := command.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		tail := strings.TrimSpace(stderr.String())
		if len(tail) > 4096 {
			tail = tail[len(tail)-4096:]
		}
		if tail == "" {
			tail = err.Error()
		}
		return fmt.Errorf("PLUGIN_COMPILE_FAILED: %s", tail)
	}
	return nil
}

func copyBuildFile(source, destination string) error {
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	return copyBuildArtifact(file, destination)
}

func copyDecoderSchemas(sourceDir, packageDir string, manifest Manifest) error {
	if len(manifest.Decoders) == 0 {
		return nil
	}
	source, err := os.OpenRoot(sourceDir)
	if err != nil {
		return err
	}
	defer source.Close()
	copied := map[string]bool{"plugin.json": true, manifest.Entrypoint: true}
	for _, decoder := range manifest.Decoders {
		for _, schemaPath := range []string{decoder.SchemaPath, decoder.ContextSchemaPath} {
			if schemaPath == "" || copied[schemaPath] {
				continue
			}
			if !RelativePath(schemaPath) {
				return errors.New("PLUGIN_DECODER_MANIFEST_INVALID")
			}
			file, err := source.Open(schemaPath)
			if err != nil {
				return err
			}
			if err = copyBuildArtifact(file, filepath.Join(packageDir, schemaPath)); err != nil {
				return err
			}
			copied[schemaPath] = true
		}
	}
	return nil
}

func copyBuildArtifact(file *os.File, destination string) error {
	info, err := file.Stat()
	if err != nil {
		return errors.Join(err, file.Close())
	}
	if !info.Mode().IsRegular() {
		return errors.Join(errors.New("PLUGIN_REGULAR_FILE_REQUIRED"), file.Close())
	}
	err = copyFile(destination, file, info.Mode())
	return errors.Join(err, file.Close())
}

func syncTree(root string) error {
	directories := []string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			directories = append(directories, path)
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		return errors.Join(file.Sync(), file.Close())
	})
	if err != nil {
		return err
	}
	for index := len(directories) - 1; index >= 0; index-- {
		if err = syncDirectory(directories[index]); err != nil {
			return err
		}
	}
	return nil
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

func goSourcePackage(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "go.mod"))
	return err == nil && info.Mode().IsRegular()
}
