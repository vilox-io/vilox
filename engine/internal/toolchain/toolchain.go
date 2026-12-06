// Package toolchain owns the small, pinned third-party tools Vilox installs
// into its runtime directory. Device discovery treats the published copies as
// ordinary candidates; these downloads never replace a user-selected SDK.
package toolchain

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"dev.vilox/engine/internal/localipc"
	"dev.vilox/engine/internal/runtimecontrol"
)

const (
	adbArchiveID = "37.0.3"
	adbURL       = "https://dl.google.com/android/repository/platform-tools_r37.0.3-darwin.zip"
	// Google publishes SHA-1 for this archive; this SHA-256 was computed from
	// the pinned artifact on 2026-12-05.
	adbSHA256    = "df21339b9371fef9b19264404338dc686f59a88a1dce634b963da344909001d6"
	hdcArchiveID = "5.1.0.107"
	hdcURL       = "https://repo.huaweicloud.com/openharmony/os/5.1.0-Release/ohos-sdk-mac-public.tar.gz"
	// Matches the publisher's .sha256 beside the pinned release archive.
	hdcSHA256    = "e4dea057e8f57a567ae8e6d45a3a20cafa10bc774c1e5f13ad6f154baaa6985c"
	hdcNestedZip = "sdk/packages/ohos-sdk/darwin/toolchains-darwin-x64-5.1.0.107-Release.zip"
)

// ManagedADBPath is the pinned managed adb path under the runtime root.
func ManagedADBPath() (string, error) {
	root, err := toolsRoot()
	if err != nil {
		return "", err
	}
	return adbExecutable(filepath.Join(root, "adb", adbArchiveID)), nil
}

// ManagedHDCPath is the pinned managed hdc path under the runtime root.
func ManagedHDCPath() (string, error) {
	root, err := toolsRoot()
	if err != nil {
		return "", err
	}
	return hdcExecutable(filepath.Join(root, "hdc", hdcArchiveID)), nil
}

func toolsRoot() (string, error) {
	runtime, err := runtimecontrol.DefaultPaths()
	if err != nil {
		return "", err
	}
	return filepath.Join(runtime.Root, "tools"), nil
}

func adbExecutable(root string) string {
	return filepath.Join(root, "platform-tools", "adb")
}

func hdcExecutable(root string) string {
	return filepath.Join(root, "toolchains", "hdc")
}

// EnsureADB publishes the pinned Android platform-tools archive into the
// managed tool directory and returns its executable.
func EnsureADB(ctx context.Context, progress io.Writer) (string, error) {
	return ensureTool(ctx, progress, install{
		name:       "adb",
		version:    adbArchiveID,
		url:        adbURL,
		sha256:     adbSHA256,
		executable: adbExecutable,
		validate:   ValidateADB,
		extract:    extractADB,
		probe:      []string{"version"},
	})
}

// EnsureHDC publishes only the OpenHarmony toolchains subtree. Its
// oh-uni-package.json is required by the same vendor validation used during
// device discovery.
func EnsureHDC(ctx context.Context, progress io.Writer) (string, error) {
	return ensureTool(ctx, progress, install{
		name:       "hdc",
		version:    hdcArchiveID,
		url:        hdcURL,
		sha256:     hdcSHA256,
		executable: hdcExecutable,
		validate:   ValidateOpenHarmonyHDC,
		extract:    extractHDC,
		probe:      []string{"-v"},
	})
}

type install struct {
	name       string
	version    string
	url        string
	sha256     string
	executable func(string) string
	validate   func(string) error
	extract    func(context.Context, string, string) error
	probe      []string
}

func ensureTool(ctx context.Context, progress io.Writer, item install) (string, error) {
	root, err := toolsRoot()
	if err != nil {
		return "", err
	}
	if err = localipc.SecureDir(root); err != nil {
		return "", err
	}
	toolDir := filepath.Join(root, item.name)
	if err = localipc.SecureDir(toolDir); err != nil {
		return "", err
	}
	destination := filepath.Join(toolDir, item.version)
	executable := item.executable(destination)
	if _, statErr := os.Lstat(destination); statErr == nil {
		if err := item.validate(executable); err != nil {
			return "", fmt.Errorf("TOOLCHAIN_MANAGED_TOOL_INVALID: %s", destination)
		}
		return executable, nil
	} else if !os.IsNotExist(statErr) {
		return "", statErr
	}

	staging, err := os.MkdirTemp(root, ".staging-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	if err = os.Chmod(staging, 0700); err != nil {
		return "", err
	}
	archive := filepath.Join(staging, "archive")
	note(progress, "下载 %s %s", item.name, item.version)
	if err = download(ctx, item.url, archive, item.sha256, progress); err != nil {
		return "", err
	}
	payload := filepath.Join(staging, "payload")
	if err = localipc.SecureDir(payload); err != nil {
		return "", err
	}
	if err = item.extract(ctx, archive, payload); err != nil {
		return "", err
	}
	executable = item.executable(payload)
	if err = item.validate(executable); err != nil {
		return "", fmt.Errorf("TOOLCHAIN_PAYLOAD_INVALID: %w", err)
	}
	if err = probeExecutable(ctx, executable, item.probe...); err != nil {
		return "", err
	}
	if err = syncDirectories(payload); err != nil {
		return "", err
	}
	if err = os.Rename(payload, destination); err != nil {
		return "", err
	}
	if err = syncDirectory(toolDir); err != nil {
		return "", err
	}
	if err = syncDirectory(root); err != nil {
		return "", err
	}
	return item.executable(destination), nil
}

// ValidateADB admits only a regular executable named adb.
func ValidateADB(command string) error {
	return validateExecutable(command, "adb", "Android adb tool unavailable")
}

// ValidateOpenHarmonyHDC proves a candidate belongs to the OpenHarmony
// toolchain rather than HMS Core's external bridge. Version strings and
// target-list output are identical between the two, so admission uses stable
// package artifacts next to the executable.
func ValidateOpenHarmonyHDC(command string) error {
	if filepath.Base(command) != "hdc" {
		return errors.New("OpenHarmony hdc tool unavailable")
	}
	info, err := os.Stat(command)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.New("OpenHarmony hdc tool unavailable")
	}
	dir := filepath.Dir(command)
	if _, err = os.Stat(filepath.Join(dir, "oh-uni-package.json")); err != nil {
		return errors.New("OpenHarmony hdc tool unavailable")
	}
	for _, external := range []string{"HdcExternal", "libexternal_hdc.dylib"} {
		if _, err = os.Stat(filepath.Join(dir, external)); err == nil {
			return errors.New("OpenHarmony hdc tool unavailable")
		}
	}
	return nil
}

func validateExecutable(command, name, unavailable string) error {
	if filepath.Base(command) != name {
		return errors.New(unavailable)
	}
	info, err := os.Stat(command)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.New(unavailable)
	}
	return nil
}

func probeExecutable(ctx context.Context, command string, args ...string) error {
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(probeCtx, command, args...).Run(); err != nil {
		return fmt.Errorf("TOOLCHAIN_EXECUTABLE_INVALID: %s", filepath.Base(command))
	}
	return nil
}

func download(ctx context.Context, source, destination, wantSHA256 string, progress io.Writer) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return fmt.Errorf("TOOLCHAIN_DOWNLOAD_FAILED: %w", err)
	}
	request.Header.Set("User-Agent", "vilox-toolchain/1.1.1")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return fmt.Errorf("TOOLCHAIN_DOWNLOAD_FAILED: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("TOOLCHAIN_DOWNLOAD_FAILED: HTTP %d", response.StatusCode)
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	digest := sha256.New()
	var body io.Reader = response.Body
	if response.ContentLength > 0 && progress != nil {
		body = &progressReader{reader: body, total: response.ContentLength, output: progress, next: 10}
	}
	_, copyErr := io.Copy(file, io.TeeReader(body, digest))
	if copyErr == nil {
		copyErr = file.Sync()
	}
	closeErr := file.Close()
	if copyErr != nil {
		return fmt.Errorf("TOOLCHAIN_DOWNLOAD_FAILED: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("TOOLCHAIN_DOWNLOAD_FAILED: %w", closeErr)
	}
	actual := hex.EncodeToString(digest.Sum(nil))
	if actual != strings.ToLower(wantSHA256) {
		return fmt.Errorf("TOOLCHAIN_SHA256_MISMATCH: expected %s, got %s", wantSHA256, actual)
	}
	note(progress, "校验通过 %s", filepath.Base(source))
	return nil
}

type progressReader struct {
	reader io.Reader
	total  int64
	read   int64
	next   int
	output io.Writer
}

func (r *progressReader) Read(buffer []byte) (int, error) {
	n, err := r.reader.Read(buffer)
	r.read += int64(n)
	if r.total > 0 {
		percent := int(float64(r.read) * 100 / float64(r.total))
		if percent >= r.next {
			note(r.output, "下载进度 %d%%", percent)
			r.next = (percent/10 + 1) * 10
		}
	}
	return n, err
}

func extractADB(ctx context.Context, archive, payload string) error {
	if err := extractZip(ctx, archive, payload, func(name string) bool {
		return name == "platform-tools" || strings.HasPrefix(name, "platform-tools/")
	}); err != nil {
		return err
	}
	command := adbExecutable(payload)
	if err := os.Chmod(command, 0500); err != nil {
		return err
	}
	info, err := os.Stat(command)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("TOOLCHAIN_ARCHIVE_INVALID: platform-tools/adb missing")
	}
	return nil
}

func extractHDC(ctx context.Context, archive, payload string) error {
	outer, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer outer.Close()
	gzipReader, err := gzip.NewReader(outer)
	if err != nil {
		return fmt.Errorf("TOOLCHAIN_ARCHIVE_INVALID: %w", err)
	}
	defer gzipReader.Close()
	tarReader := tar.NewReader(gzipReader)
	nested := filepath.Join(filepath.Dir(archive), "toolchains.zip")
	found := false
	for {
		header, nextErr := tarReader.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return fmt.Errorf("TOOLCHAIN_ARCHIVE_INVALID: %w", nextErr)
		}
		if path.Clean(header.Name) != hdcNestedZip {
			continue
		}
		if found {
			return errors.New("TOOLCHAIN_ARCHIVE_INVALID: duplicate toolchains archive")
		}
		if header.Typeflag != tar.TypeReg || header.Size <= 0 {
			return errors.New("TOOLCHAIN_ARCHIVE_INVALID: toolchains entry is not a file")
		}
		if err = writeFile(ctx, nested, io.LimitReader(tarReader, header.Size), 0600, false); err != nil {
			return err
		}
		found = true
		break
	}
	if !found {
		return errors.New("TOOLCHAIN_ARCHIVE_INVALID: toolchains archive missing")
	}
	if err = extractZip(ctx, nested, payload, func(name string) bool {
		return name == "toolchains" || strings.HasPrefix(name, "toolchains/")
	}); err != nil {
		return err
	}
	command := hdcExecutable(payload)
	if err = os.Chmod(command, 0500); err != nil {
		return err
	}
	if err = ValidateOpenHarmonyHDC(command); err != nil {
		return errors.New("TOOLCHAIN_PAYLOAD_INVALID: missing OpenHarmony toolchain metadata")
	}
	return nil
}

func extractZip(ctx context.Context, archive, destination string, include func(string) bool) error {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("TOOLCHAIN_ARCHIVE_INVALID: %w", err)
	}
	defer reader.Close()
	for _, file := range reader.File {
		if err = ctx.Err(); err != nil {
			return err
		}
		name := path.Clean(file.Name)
		if !include(name) {
			continue
		}
		if file.FileInfo().IsDir() || strings.HasSuffix(file.Name, "/") {
			if err = os.MkdirAll(filepath.Join(destination, filepath.FromSlash(name)), 0700); err != nil {
				return err
			}
			continue
		}
		if file.Mode()&os.ModeSymlink != 0 || file.Mode()&os.ModeType != 0 {
			return fmt.Errorf("TOOLCHAIN_ARCHIVE_INVALID: unsupported entry %s", file.Name)
		}
		target, err := archiveDestination(destination, name)
		if err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		executable := file.Mode().Perm()&0111 != 0
		if err = writeZipEntry(ctx, file, target, executable); err != nil {
			return err
		}
	}
	return nil
}

func writeZipEntry(ctx context.Context, entry *zip.File, destination string, executable bool) error {
	input, err := entry.Open()
	if err != nil {
		return err
	}
	defer input.Close()
	mode := os.FileMode(0400)
	if executable {
		mode = 0500
	}
	return writeFile(ctx, destination, input, mode, true)
}

func writeFile(ctx context.Context, destination string, source io.Reader, mode os.FileMode, sync bool) error {
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, contextReader{ctx: ctx, reader: source})
	if copyErr == nil && sync {
		copyErr = output.Sync()
	}
	if copyErr == nil {
		copyErr = output.Chmod(mode)
	}
	return errors.Join(copyErr, output.Close())
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

func archiveDestination(root, name string) (string, error) {
	if name == "" || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") || strings.Contains(name, `\`) {
		return "", fmt.Errorf("TOOLCHAIN_ARCHIVE_INVALID: unsafe path %s", name)
	}
	destination := filepath.Join(root, filepath.FromSlash(name))
	relative, err := filepath.Rel(root, destination)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("TOOLCHAIN_ARCHIVE_INVALID: unsafe path %s", name)
	}
	return destination, nil
}

func syncDirectories(root string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		return syncDirectory(path)
	})
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

func note(output io.Writer, format string, args ...any) {
	if output != nil {
		fmt.Fprintf(output, format+"\n", args...)
	}
}
