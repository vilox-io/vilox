package extensions

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	goversion "go/version"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/localipc"
	"github.com/vilox-io/vilox/engine/internal/toolchain"
)

const GoToolchainMinimumVersion = "go1.26.0"

func BuildGoPlugin(ctx context.Context, m Manager, sourceDir string, progress func(phase, detail string)) (string, error) {
	sourceSnapshot, err := os.MkdirTemp("", "vilox-plugin-source-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(sourceSnapshot)
	return m.PreparePlugin(ctx, sourceDir, sourceSnapshot, "", progress)
}

// PreparePlugin materializes exactly one source snapshot in the caller's
// temporary directory. Publication reads that snapshot; installation uses
// the resulting package. Only catalog entries can also be prebuilt packages.
func (m Manager) PreparePlugin(ctx context.Context, sourceDir, snapshot, catalogDigest string, progress func(phase, detail string)) (string, error) {
	root, err := filepath.EvalSymlinks(sourceDir)
	if err != nil {
		return "", err
	}
	var files []string
	if catalogDigest != "" {
		files, err = trackedPluginFiles(ctx, root)
	} else {
		files, err = localPluginFiles(ctx, root)
	}
	if err != nil {
		return "", err
	}
	digest, err := pluginSourceDigest(ctx, root, files, snapshot)
	if err != nil {
		return "", err
	}
	if catalogDigest != "" && digest != catalogDigest {
		return "", errors.New("CATALOG_PACKAGE_DIGEST_MISMATCH")
	}
	if !goSourcePackage(snapshot) {
		manifest, err := ReadSourceManifest(snapshot)
		if err != nil {
			return "", err
		}
		if len(manifest.Artifacts) != 0 {
			if progress != nil {
				progress("install", "Preparing verified host artifact")
			}
			return m.prepareArtifact(ctx, snapshot, manifest)
		}
		_, err = readInstallManifest(snapshot, contracts.CommandNamespaces())
		return snapshot, err
	}
	manifest, err := ReadSourceManifest(snapshot)
	if err != nil {
		return "", err
	}
	if err = validateGoModule(snapshot); err != nil {
		return "", err
	}
	return m.buildGoPlugin(ctx, snapshot, digest, manifest, progress)
}

const pluginSDKModule = "github.com/vilox-io/vilox"

func validateGoModule(root string) error {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("PLUGIN_GO_MOD_MISSING")
	}
	if err != nil {
		return err
	}
	module, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return fmt.Errorf("PLUGIN_GO_MOD_INVALID: %w", err)
	}
	var sdkVersion string
	for _, requirement := range module.Require {
		if requirement.Mod.Path == pluginSDKModule {
			sdkVersion = requirement.Mod.Version
			if semver.Canonical(sdkVersion) != sdkVersion || semver.Prerelease(sdkVersion) != "" || sdkVersion == "v0.0.0" {
				return errors.New("PLUGIN_SDK_RELEASE_REQUIRED")
			}
		}
	}
	for _, replacement := range module.Replace {
		if replacement.Old.Path == pluginSDKModule || replacement.New.Path == pluginSDKModule ||
			sdkVersion != "" && replacement.New.Version == "" {
			return errors.New("PLUGIN_SDK_REPLACE_INVALID")
		}
	}
	vendor, err := os.ReadFile(filepath.Join(root, "vendor", "modules.txt"))
	if errors.Is(err, os.ErrNotExist) {
		if len(module.Require) > 0 {
			return errors.New("PLUGIN_VENDOR_MISSING")
		}
		return nil
	}
	if err != nil {
		return err
	}
	// Go checks general vendor consistency at build time. The SDK also
	// requires an exact, unreplaced release even for older module formats.
	found := false
	for line := range strings.Lines(string(vendor)) {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "#" || fields[1] != pluginSDKModule {
			continue
		}
		if len(fields) != 3 || fields[2] != sdkVersion {
			return errors.New("PLUGIN_SDK_VENDOR_MISMATCH")
		}
		found = true
	}
	if sdkVersion != "" && !found {
		return errors.New("PLUGIN_SDK_VENDOR_MISMATCH")
	}
	return nil
}

func (m Manager) buildGoPlugin(ctx context.Context, sourceSnapshot, sourceDigest string, manifest Manifest, progress func(phase, detail string)) (string, error) {
	goPath, err := findGoForPlugin(ctx)
	if err != nil {
		return "", err
	}
	environment := goPluginBuildEnvironment()
	goEnv, err := readGoBuildEnv(ctx, goPath, sourceSnapshot, environment)
	if err != nil {
		return "", err
	}
	key, err := goBuildCacheKey(manifest, sourceDigest, goPath, goEnv)
	if err != nil {
		return "", err
	}

	cacheRoot := filepath.Join(m.Root, "plugin-build-cache")
	if err = localipc.SecureDir(cacheRoot); err != nil {
		return "", err
	}
	cacheDir := filepath.Join(cacheRoot, key)
	entrypoint := filepath.FromSlash(manifest.Entrypoint)
	cachedPackage := filepath.Join(cacheDir, "pkg")
	if goBuildCacheReady(cacheDir, entrypoint) {
		return cachedPackage, nil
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
	if err = runGoBuild(ctx, goPath, sourceSnapshot, binary, environment); err != nil {
		return "", err
	}

	// Building a library with -o succeeds too, but produces an archive.
	if !executableRegular(binary) {
		return "", errors.New("PLUGIN_GO_MAIN_REQUIRED")
	}
	builtPackage := filepath.Join(staging, "pkg")
	if err = localipc.SecureDir(builtPackage); err != nil {
		return "", err
	}
	if err = copyBuildFile(filepath.Join(sourceSnapshot, "plugin.json"), filepath.Join(builtPackage, "plugin.json")); err != nil {
		return "", err
	}
	if err = copyBuildFile(binary, filepath.Join(builtPackage, entrypoint)); err != nil {
		return "", err
	}
	if err = copyDecoderSchemas(sourceSnapshot, builtPackage, manifest); err != nil {
		return "", err
	}
	if _, err = readInstallManifest(builtPackage, contracts.CommandNamespaces()); err != nil {
		return "", err
	}
	if err = syncTree(staging); err != nil {
		return "", err
	}
	if err = os.Rename(staging, cacheDir); err != nil {
		if goBuildCacheReady(cacheDir, entrypoint) {
			return cachedPackage, nil
		}
		return "", err
	}
	if err = syncDirectory(cacheRoot); err != nil {
		return "", err
	}
	return cachedPackage, nil
}

func ParseGoToolchainVersion(output string) (string, bool) {
	for _, field := range strings.Fields(output) {
		if goversion.IsValid(field) {
			return field, true
		}
	}
	return "", false
}

func GoToolchainVersionSupported(output string) bool {
	parsed, ok := ParseGoToolchainVersion(output)
	return ok && supportedParsedGoVersion(parsed)
}

func supportedParsedGoVersion(parsed string) bool {
	return goversion.Compare(parsed, GoToolchainMinimumVersion) >= 0
}

func ProbeGoToolchain(ctx context.Context, goPath string) (string, error) {
	if _, err := os.Stat(goPath); errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%s 不存在", goPath)
	}
	commandCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	command := exec.CommandContext(commandCtx, goPath, "version")
	command.Env = envvars.Merge(os.Environ(), map[string]string{"GOTOOLCHAIN": "local"}, nil)
	output, err := command.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if errors.Is(commandCtx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("%s 执行 go version 超时", goPath)
	}
	if err != nil {
		return "", fmt.Errorf("%s 执行 go version 失败", goPath)
	}
	parsed, ok := ParseGoToolchainVersion(string(output))
	if !ok {
		return "", fmt.Errorf("%s 输出的 Go 版本无法识别", goPath)
	}
	if !supportedParsedGoVersion(parsed) {
		return "", fmt.Errorf("%s 版本为 %s，低于 Go %s", goPath, parsed, goToolchainMinimumText())
	}
	return parsed, nil
}

func SelectGoToolchain(ctx context.Context) (string, string, error) {
	candidates := make([]string, 0, 2)
	if path, err := exec.LookPath("go"); err == nil {
		candidates = append(candidates, path)
	}
	managedPath, managedErr := toolchain.ManagedGoPath()
	if managedErr == nil && (len(candidates) == 0 || filepath.Clean(candidates[0]) != filepath.Clean(managedPath)) {
		candidates = append(candidates, managedPath)
	}
	if len(candidates) == 0 {
		if managedErr != nil {
			return "", "", fmt.Errorf("未找到 Go %s 工具链：%v", goToolchainMinimumText(), managedErr)
		}
		return "", "", fmt.Errorf("未安装 Go %s 或更高版本", goToolchainMinimumText())
	}
	failures := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		parsed, err := ProbeGoToolchain(ctx, candidate)
		if err == nil {
			return candidate, parsed, nil
		}
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		failures = append(failures, err.Error())
	}
	if managedErr != nil {
		failures = append(failures, managedErr.Error())
	}
	return "", "", fmt.Errorf("未找到可用的 Go %s 工具链：%s", goToolchainMinimumText(), strings.Join(failures, "；"))
}

func goToolchainMinimumText() string {
	return strings.TrimPrefix(GoToolchainMinimumVersion, "go")
}

func findGoForPlugin(ctx context.Context) (string, error) {
	goPath, _, err := SelectGoToolchain(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", goToolchainMissing()
	}
	return goPath, nil
}

func supportedGoVersion(output string) bool {
	return GoToolchainVersionSupported(output)
}

func goToolchainMissing() error {
	return errors.New("PLUGIN_GO_TOOLCHAIN_MISSING: Go " + goToolchainMinimumText() + " or newer is required; run `vilox status --fix`")
}

func executableRegular(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

func runGoBuild(ctx context.Context, goPath, sourceDir, destination string, environment []string) error {
	var stderr bytes.Buffer
	arguments := append([]string{"build"}, goPluginBuildFlags...)
	arguments = append(arguments, "-o", destination, ".")
	command := exec.CommandContext(ctx, goPath, arguments...)
	command.Dir = sourceDir
	command.Env = environment
	command.Stderr = &stderr
	err := command.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return goPluginCommandError(err, stderr.String())
	}
	return nil
}

func goPluginCommandError(err error, stderr string) error {
	tail := strings.TrimSpace(stderr)
	if len(tail) > 4096 {
		tail = tail[len(tail)-4096:]
	}
	if tail == "" {
		tail = err.Error()
	}
	return fmt.Errorf("PLUGIN_COMPILE_FAILED: %s", tail)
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
