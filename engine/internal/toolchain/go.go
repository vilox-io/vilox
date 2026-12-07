package toolchain

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

const goArchiveID = "go1.23.4"

var goSHA256 = map[string]string{
	"darwin/amd64": "6700067389a53a1607d30aa8d6e01d198230397029faa0b109e89bc871ab5a0e",
	"darwin/arm64": "87d2bb0ad4fe24d2a0685a55df321e0efe4296419a9b3de03369dbe60b8acd3a",
	"linux/amd64":  "6924efde5de86fe277676e929dc9917d466efa02fb934197bc2eba35d5680971",
	"linux/arm64":  "16e5017863a7f6071363782b1b8042eb12c6ca4f4cd71528b2123f0a1275b13e",
}

func ManagedGoPath() (string, error) {
	platform := runtime.GOOS + "/" + runtime.GOARCH
	if _, ok := goSHA256[platform]; !ok {
		return "", fmt.Errorf("TOOLCHAIN_PLATFORM_UNSUPPORTED: %s", platform)
	}
	root, err := toolsRoot()
	if err != nil {
		return "", err
	}
	return goExecutable(filepath.Join(root, "go", goArchiveID)), nil
}

func EnsureGo(ctx context.Context, progress io.Writer) (string, error) {
	platform := runtime.GOOS + "/" + runtime.GOARCH
	sha256, ok := goSHA256[platform]
	if !ok {
		return "", fmt.Errorf("TOOLCHAIN_PLATFORM_UNSUPPORTED: %s", platform)
	}
	return ensureTool(ctx, progress, install{
		name:       "go",
		version:    goArchiveID,
		url:        "https://go.dev/dl/" + goArchiveID + "." + runtime.GOOS + "-" + runtime.GOARCH + ".tar.gz",
		sha256:     sha256,
		executable: goExecutable,
		validate:   ValidateGo,
		extract:    extractGo,
		probe:      []string{"version"},
	})
}

func ValidateGo(command string) error {
	if err := validateExecutable(command, "go", "Go toolchain unavailable"); err != nil {
		return err
	}
	if err := exec.Command(command, "version").Run(); err != nil {
		return errors.New("Go toolchain unavailable")
	}
	return nil
}

func goExecutable(root string) string {
	return filepath.Join(root, "go", "bin", "go")
}

func extractGo(ctx context.Context, archive, payload string) error {
	input, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer input.Close()
	gzipReader, err := gzip.NewReader(input)
	if err != nil {
		return fmt.Errorf("TOOLCHAIN_ARCHIVE_INVALID: %w", err)
	}
	defer gzipReader.Close()
	tarReader := tar.NewReader(gzipReader)
	for {
		header, nextErr := tarReader.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return fmt.Errorf("TOOLCHAIN_ARCHIVE_INVALID: %w", nextErr)
		}
		name := path.Clean(header.Name)
		if name != "go" && !strings.HasPrefix(name, "go/") {
			continue
		}
		target, destinationErr := archiveDestination(payload, name)
		if destinationErr != nil {
			return destinationErr
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err = os.MkdirAll(target, 0700); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			if err = writeFile(ctx, target, tarReader, header.FileInfo().Mode().Perm(), true); err != nil {
				return err
			}
		default:
			return fmt.Errorf("TOOLCHAIN_ARCHIVE_INVALID: unsupported entry %s", header.Name)
		}
	}
	if err = ValidateGo(goExecutable(payload)); err != nil {
		return fmt.Errorf("TOOLCHAIN_ARCHIVE_INVALID: go executable missing")
	}
	return nil
}
