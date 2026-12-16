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
	"runtime"

	"github.com/vilox-io/vilox/engine/internal/envvars"
)

const goBuildCacheFormat = "vilox-go-plugin-cache-v2"
const goBuildOutputPlaceholder = "<output>"

var goPluginBuildFlags = []string{"-trimpath", "-buildvcs=false"}

var goBuildEnvFields = []string{
	"CGO_ENABLED",
	"GO111MODULE",
	"GO386",
	"GOAMD64",
	"GOARCH",
	"GOARM",
	"GOARM64",
	"GOEXPERIMENT",
	"GOFLAGS",
	"GOMIPS",
	"GOMIPS64",
	"GOOS",
	"GOPPC64",
	"GORISCV64",
	"GOROOT",
	"GOTOOLCHAIN",
	"GOTOOLDIR",
	"GOVERSION",
	"GOWASM",
	"GOWORK",
}

func goPluginBuildEnvironment() []string {
	return envvars.Merge(envvars.StripInternal(os.Environ()), map[string]string{
		"CGO_ENABLED": "0",
		"GOFLAGS":     "-mod=vendor",
		"GOPROXY":     "off",
		"GOTOOLCHAIN": "local",
		"GOWORK":      "off",
	}, nil)
}

func copyGoPluginSourceSnapshot(ctx context.Context, sourceDir, targetDir string) (string, error) {
	sourceRoot, err := filepath.EvalSymlinks(sourceDir)
	if err != nil {
		return "", err
	}
	source, err := os.OpenRoot(sourceRoot)
	if err != nil {
		return "", err
	}
	defer source.Close()
	hash := sha256.New()
	err = filepath.WalkDir(sourceRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(sourceRoot, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("PLUGIN_SOURCE_PATH_INVALID: %s", rel)
		}
		if entry.Name() == ".git" {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return os.MkdirAll(filepath.Join(targetDir, rel), 0700)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		input, err := source.Open(rel)
		if err != nil {
			return err
		}
		return copyGoPluginSnapshotFile(input, filepath.Join(targetDir, rel), rel, hash)
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func copyGoPluginSnapshotFile(input *os.File, destination, relativePath string, digest io.Writer) error {
	info, err := input.Stat()
	if err != nil {
		return errors.Join(err, input.Close())
	}
	if !info.Mode().IsRegular() {
		return errors.Join(errors.New("PLUGIN_REGULAR_FILE_REQUIRED"), input.Close())
	}
	if _, err = io.WriteString(digest, filepath.ToSlash(relativePath)+"\x00"); err != nil {
		return errors.Join(err, input.Close())
	}
	err = copyFile(destination, io.TeeReader(input, digest), info.Mode())
	if err == nil {
		_, err = digest.Write([]byte{0})
	}
	return errors.Join(err, input.Close())
}

func readGoBuildEnv(ctx context.Context, goPath, workDir string, environment []string) ([]byte, error) {
	arguments := append([]string{"env", "-json"}, goBuildEnvFields...)
	command := exec.CommandContext(ctx, goPath, arguments...)
	command.Dir = workDir
	command.Env = environment
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return nil, goToolchainMissing()
		}
		return nil, goPluginCommandError(err, stderr.String())
	}
	var version struct {
		Value string `json:"GOVERSION"`
	}
	if err = json.Unmarshal(output, &version); err != nil {
		return nil, fmt.Errorf("PLUGIN_GO_ENV_INVALID: %w", err)
	}
	if !supportedGoVersion(version.Value) {
		return nil, goToolchainMissing()
	}
	return output, nil
}

func goBuildCacheKey(manifest Manifest, sourceDigest, goPath string, goEnv []byte) (string, error) {
	hash := sha256.New()
	write := func(value string) {
		_, _ = io.WriteString(hash, value)
		_, _ = hash.Write([]byte{0})
	}
	write(goBuildCacheFormat)
	write(manifest.ID)
	write(manifest.Version)
	write(sourceDigest)
	write(runtime.GOOS)
	write(runtime.GOARCH)
	write("build")
	for _, flag := range goPluginBuildFlags {
		write(flag)
	}
	write("-o")
	write(goBuildOutputPlaceholder)
	write(".")
	write(string(goEnv))
	if err := hashGoToolchainExecutable(hash, goPath); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func hashGoToolchainExecutable(hash io.Writer, goPath string) error {
	file, err := os.Open(goPath)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return errors.Join(err, file.Close())
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.Join(goToolchainMissing(), file.Close())
	}
	if _, err = io.WriteString(hash, "go-executable\x00"); err != nil {
		return errors.Join(err, file.Close())
	}
	if _, err = io.Copy(hash, file); err != nil {
		return errors.Join(err, file.Close())
	}
	if _, err = hash.Write([]byte{0}); err != nil {
		return errors.Join(err, file.Close())
	}
	return file.Close()
}

func goBuildCacheReady(cacheDir, entrypoint string) bool {
	if !executableRegular(filepath.Join(cacheDir, entrypoint)) {
		return false
	}
	packageDir := filepath.Join(cacheDir, "pkg")
	if _, err := ReadManifest(packageDir); err != nil {
		return false
	}
	return executableRegular(filepath.Join(packageDir, entrypoint))
}
