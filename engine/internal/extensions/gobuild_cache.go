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
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/vilox-io/vilox/engine/contracts"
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
	if _, err := readInstallManifest(packageDir, contracts.CommandNamespaces()); err != nil {
		return false
	}
	return executableRegular(filepath.Join(packageDir, entrypoint))
}
