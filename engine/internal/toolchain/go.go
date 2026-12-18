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

const goArchiveID = "go1.26.0"

var goSHA256 = map[string]string{
	"darwin/amd64": "1ca28b7703cbea05a65b2a1d92d6b308610ef92f8824578a0874f2e60c9d5a22",
	"darwin/arm64": "b1640525dfe68f066d56f200bef7bf4dce955a1a893bd061de6754c211431023",
	"linux/amd64":  "aac1b08a0fb0c4e0a7c1555beb7b59180b05dfc5a3d62e40e9de90cd42f88235",
	"linux/arm64":  "bd03b743eb6eb4193ea3c3fd3956546bf0e3ca5b7076c8226334afe6b75704cd",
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
