package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	labReleaseMetadataName         = "release.json"
	labDefaultReleaseBase          = "https://github.com/vilox-io/vilox-lab/releases/latest/download"
	labVersionReleaseRoot          = "https://github.com/vilox-io/vilox-lab/releases/download"
	maxLabReleaseMetadataBytes     = 1 << 20
	maxLabArchiveCompressedBytes   = 1 << 30
	maxLabArchiveUncompressedBytes = 2 << 30
	maxLabArchiveMembers           = 20000
	maxLabArchiveComponentBytes    = 255
	maxLabArchivePathBytes         = 4096
)

var labHTTPClient = &http.Client{Timeout: 15 * time.Minute}

type labReleaseMetadata struct {
	SchemaVersion int64                         `json:"schemaVersion"`
	Version       string                        `json:"version"`
	Tag           string                        `json:"tag"`
	Platforms     map[string]labReleasePlatform `json:"platforms"`
}

type labReleasePlatform struct {
	Platform  string              `json:"platform"`
	Kind      string              `json:"kind"`
	AppID     string              `json:"appId"`
	Workspace labReleaseWorkspace `json:"workspace"`
	Artifact  string              `json:"artifact"`
	Archive   labReleaseArchive   `json:"archive"`
}

type labReleaseWorkspace struct {
	Name     string `json:"name"`
	Manifest string `json:"manifest"`
	Config   string `json:"config"`
	Case     string `json:"case"`
}

type labReleaseArchive struct {
	Name   string `json:"name"`
	Format string `json:"format"`
	Root   string `json:"root"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func validLabArchiveComponent(value string) bool {
	if value == "" || value == "." || value == ".." || len(value) > maxLabArchiveComponentBytes {
		return false
	}
	first := value[0]
	if !(first >= 'a' && first <= 'z' || first >= 'A' && first <= 'Z' || first >= '0' && first <= '9') {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if character >= 'a' && character <= 'z' ||
			character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' ||
			character == '.' || character == '_' || character == '-' {
			continue
		}
		return false
	}
	return true
}

func labReleaseBaseURL(version string) (string, error) {
	if version != "" && !validLabVersion(version) {
		return "", errors.New("LAB_VERSION_INVALID")
	}
	base := labDefaultReleaseBase
	if override := strings.TrimSpace(os.Getenv("VILOX_LAB_RELEASE_BASE")); override != "" {
		base = strings.TrimRight(override, "/")
	} else if version != "" {
		base = labVersionReleaseRoot + "/lab-v" + version
	}
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("LAB_RELEASE_BASE_INVALID")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = ""
	return parsed.String(), nil
}

func getLabReleaseResponse(ctx context.Context, base, name string) (*http.Response, error) {
	target, err := url.JoinPath(base, name)
	if err != nil {
		return nil, errors.New("LAB_RELEASE_BASE_INVALID")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, errors.New("LAB_RELEASE_BASE_INVALID")
	}
	request.Header.Set("User-Agent", "vilox-engine")
	response, err := labHTTPClient.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("LAB_RELEASE_DOWNLOAD_FAILED: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("LAB_RELEASE_DOWNLOAD_FAILED: HTTP %s", response.Status)
	}
	return response, nil
}

func downloadLabReleaseMetadata(ctx context.Context, base string) ([]byte, error) {
	response, err := getLabReleaseResponse(ctx, base, labReleaseMetadataName)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.ContentLength > maxLabReleaseMetadataBytes {
		return nil, errors.New("LAB_RELEASE_METADATA_INVALID")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxLabReleaseMetadataBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("LAB_RELEASE_DOWNLOAD_FAILED: %w", err)
	}
	if len(raw) > maxLabReleaseMetadataBytes {
		return nil, errors.New("LAB_RELEASE_METADATA_INVALID")
	}
	return raw, nil
}

func downloadLabReleaseArchive(ctx context.Context, base string, entry labReleasePlatform, destination string) error {
	response, err := getLabReleaseResponse(ctx, base, entry.Archive.Name)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(destination)
		}
	}()
	digest := sha256.New()
	written, copyErr := io.Copy(
		io.MultiWriter(file, digest),
		io.LimitReader(response.Body, entry.Archive.Size+1),
	)
	closeErr := file.Close()
	if copyErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("LAB_RELEASE_DOWNLOAD_FAILED: %w", copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if written != entry.Archive.Size {
		return errors.New("LAB_ARCHIVE_SIZE_MISMATCH")
	}
	if hex.EncodeToString(digest.Sum(nil)) != entry.Archive.SHA256 {
		return errors.New("LAB_ARCHIVE_SHA256_MISMATCH")
	}
	committed = true
	return nil
}

func validateLabRelease(release labReleaseMetadata, expectedVersion string) error {
	invalid := errors.New("LAB_RELEASE_METADATA_INVALID")
	if release.SchemaVersion != 1 || !validLabVersion(release.Version) ||
		release.Tag != "lab-v"+release.Version {
		return invalid
	}
	if expectedVersion != "" && release.Version != expectedVersion {
		return invalid
	}
	if len(release.Platforms) == 0 {
		return invalid
	}
	archiveNames := map[string]bool{}
	archiveRoots := map[string]bool{}
	for platform, entry := range release.Platforms {
		if !isLabPlatform(platform) || entry.Platform != platform || entry.Kind != "simulator" ||
			!providersValidLabAppID(entry.AppID) {
			return invalid
		}
		if strings.TrimSpace(entry.Workspace.Name) == "" ||
			entry.Workspace.Manifest != labExampleManifest ||
			entry.Workspace.Config != labExampleConfig ||
			entry.Workspace.Case != labExampleCase {
			return invalid
		}
		if !validLabArtifactPath(platform, entry.Artifact) {
			return invalid
		}
		archive := entry.Archive
		if archive.Format != "tar.gz" || archive.Size < 1 ||
			archive.Size > maxLabArchiveCompressedBytes || !validLabSHA256(archive.SHA256) {
			return invalid
		}
		if !validLabArchiveComponent(archive.Root) || len(archive.Name) > maxLabArchiveComponentBytes ||
			!strings.HasSuffix(archive.Name, ".tar.gz") ||
			archive.Name != archive.Root+".tar.gz" {
			return invalid
		}
		if archiveNames[archive.Name] || archiveRoots[archive.Root] {
			return invalid
		}
		archiveNames[archive.Name] = true
		archiveRoots[archive.Root] = true
	}
	return nil
}

func fetchLabRelease(ctx context.Context, version string) (labReleaseMetadata, string, error) {
	base, err := labReleaseBaseURL(version)
	if err != nil {
		return labReleaseMetadata{}, "", err
	}
	raw, err := downloadLabReleaseMetadata(ctx, base)
	if err != nil {
		return labReleaseMetadata{}, "", err
	}
	var release labReleaseMetadata
	if err := decodeLabJSON(raw, &release); err != nil {
		return labReleaseMetadata{}, "", fmt.Errorf("LAB_RELEASE_METADATA_INVALID: %w", err)
	}
	if err := validateLabRelease(release, version); err != nil {
		return labReleaseMetadata{}, "", err
	}
	return release, base, nil
}

func (s *Server) prepareLabPlatform(ctx context.Context, staging, releaseBase string, entry labReleasePlatform) (labPreparedPlatform, []byte, error) {
	if !isLabPlatform(entry.Platform) || !validLabArchiveComponent(entry.Archive.Root) ||
		entry.Archive.Name != entry.Archive.Root+".tar.gz" {
		return labPreparedPlatform{}, nil, errors.New("LAB_RELEASE_METADATA_INVALID")
	}
	platformDir := filepath.Join(staging, entry.Platform)
	if err := os.MkdirAll(platformDir, 0700); err != nil {
		return labPreparedPlatform{}, nil, err
	}
	archivePath := filepath.Join(platformDir, entry.Archive.Name)
	if err := downloadLabReleaseArchive(ctx, releaseBase, entry, archivePath); err != nil {
		return labPreparedPlatform{}, nil, err
	}
	workspaceRoot, err := extractLabArchive(ctx, archivePath, platformDir, entry.Archive.Root)
	if err != nil {
		return labPreparedPlatform{}, nil, err
	}
	caseData, configBlock, err := s.validateLabExtractedWorkspace(ctx, workspaceRoot, entry)
	if err != nil {
		return labPreparedPlatform{}, nil, err
	}
	return labPreparedPlatform{
		platform: entry.Platform,
		entry: labInstalledPlatform{
			AppID:         entry.AppID,
			Artifact:      entry.Artifact,
			ArchiveSHA256: entry.Archive.SHA256,
		},
		artifactPath: filepath.Join(workspaceRoot, filepath.FromSlash(entry.Artifact)),
		configBlock:  configBlock,
	}, caseData, nil
}

func extractLabArchive(ctx context.Context, archivePath, destination, rootName string) (string, error) {
	invalid := func(reason string) error {
		return fmt.Errorf("LAB_ARCHIVE_INVALID: %s", reason)
	}
	if !validLabArchiveComponent(rootName) {
		return "", invalid("invalid root")
	}
	archiveFile, err := os.Open(archivePath)
	if err != nil {
		return "", err
	}
	defer archiveFile.Close()
	compressed, err := gzip.NewReader(archiveFile)
	if err != nil {
		return "", invalid(err.Error())
	}
	defer compressed.Close()

	rootPath := filepath.Join(destination, rootName)
	if err := os.Mkdir(rootPath, 0755); err != nil {
		return "", err
	}
	dirModes := map[string]os.FileMode{rootPath: 0755}
	seen := map[string]bool{}
	var total int64
	members := 0
	sawFile := false
	reader := tar.NewReader(compressed)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		header, nextErr := reader.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return "", invalid(nextErr.Error())
		}
		members++
		if members > maxLabArchiveMembers {
			return "", invalid("too many members")
		}
		var isDirectory bool
		switch header.Typeflag {
		case tar.TypeDir:
			isDirectory = true
		case tar.TypeReg, tar.TypeRegA:
		default:
			return "", invalid("unsupported member type")
		}
		if header.Linkname != "" {
			return "", invalid("link member")
		}
		if header.Size < 0 || (isDirectory && header.Size != 0) {
			return "", invalid("invalid member size")
		}

		name := header.Name
		if name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\\x00") {
			return "", invalid("invalid member name")
		}
		if isDirectory {
			name = strings.TrimSuffix(name, "/")
		}
		if name == "" || len(name) > maxLabArchivePathBytes {
			return "", invalid("invalid member name")
		}
		parts := strings.Split(name, "/")
		for _, part := range parts {
			if part == "" || part == "." || part == ".." {
				return "", invalid("unsafe member name")
			}
		}
		if parts[0] != rootName {
			return "", invalid("member outside root")
		}
		normalized := strings.Join(parts, "/")
		if seen[normalized] {
			return "", invalid("duplicate member")
		}
		seen[normalized] = true

		target := filepath.Join(destination, filepath.FromSlash(normalized))
		relative, err := filepath.Rel(destination, target)
		if err != nil || relative == "." || relative == ".." ||
			strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
			return "", invalid("member escapes destination")
		}
		parent := path.Dir(normalized)
		if parent != "." {
			if err := ensureLabDirectory(destination, parent, 0755); err != nil {
				return "", invalid("parent directory invalid")
			}
		}

		if isDirectory {
			info, err := os.Lstat(target)
			if errors.Is(err, fs.ErrNotExist) {
				if err := os.Mkdir(target, 0700); err != nil {
					return "", err
				}
				info, err = os.Lstat(target)
			}
			if err != nil {
				return "", err
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return "", invalid("directory collision")
			}
			dirModes[target] = os.FileMode(header.Mode)&0777 | 0700
			continue
		}

		if header.Size > maxLabArchiveUncompressedBytes-total {
			return "", invalid("uncompressed size limit")
		}
		total += header.Size
		if _, err := os.Lstat(target); err == nil {
			return "", invalid("file collision")
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return "", invalid("file collision")
		}
		written, copyErr := io.Copy(output, io.LimitReader(reader, header.Size))
		closeErr := output.Close()
		if copyErr != nil {
			return "", invalid(copyErr.Error())
		}
		if closeErr != nil {
			return "", closeErr
		}
		if written != header.Size {
			return "", invalid("truncated member")
		}
		if err := os.Chmod(target, os.FileMode(header.Mode)&0777|0600); err != nil {
			return "", err
		}
		sawFile = true
	}
	if !sawFile {
		return "", invalid("empty archive")
	}
	directories := make([]string, 0, len(dirModes))
	for directory := range dirModes {
		directories = append(directories, directory)
	}
	sort.Slice(directories, func(i, j int) bool {
		return len(directories[i]) > len(directories[j])
	})
	for _, directory := range directories {
		if err := os.Chmod(directory, dirModes[directory]); err != nil {
			return "", err
		}
	}
	return rootPath, nil
}

func (s *Server) validateLabExtractedWorkspace(ctx context.Context, root string, entry labReleasePlatform) ([]byte, string, error) {
	invalid := errors.New("LAB_WORKSPACE_INVALID")
	rootInfo, err := os.Lstat(root)
	if err != nil || rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return nil, "", invalid
	}
	rawExample, present, err := readLabRegularFile(root, labExampleManifest, maxLabReleaseMetadataBytes)
	if err != nil || !present {
		return nil, "", invalid
	}
	var example labExampleDocument
	if err := decodeLabJSON(rawExample, &example); err != nil {
		return nil, "", invalid
	}
	if strings.TrimSpace(example.Name) == "" || example.Case != labExampleCase ||
		len(example.Apps) != 1 || example.Apps[entry.Platform] != entry.AppID {
		return nil, "", invalid
	}
	config, present, err := readLabRegularFile(root, labExampleConfig, maxLabConfigBytes)
	if err != nil || !present || len(bytes.TrimSpace(config)) == 0 {
		return nil, "", invalid
	}
	analysis, err := s.analyzeLabConfig(ctx, config)
	if err != nil {
		return nil, "", invalid
	}
	platform := analysis.Platforms[entry.Platform]
	if platform.Error != "" || !platform.Found {
		return nil, "", invalid
	}
	if platform.AppID == nil || platform.Artifact == nil ||
		*platform.AppID != entry.AppID || *platform.Artifact != entry.Artifact {
		return nil, "", invalid
	}
	configBlock := platform.Block
	caseData, present, err := readLabRegularFile(root, labExampleCase, maxLabCaseBytes)
	if err != nil || !present || len(bytes.TrimSpace(caseData)) == 0 {
		return nil, "", invalid
	}
	if !labArtifactHasContent(root, entry.Platform, entry.Artifact) {
		return nil, "", invalid
	}
	if err := validateLabArchiveLayout(root, entry); err != nil {
		return nil, "", err
	}
	return caseData, configBlock, nil
}

func validateLabArchiveLayout(root string, entry labReleasePlatform) error {
	invalid := errors.New("LAB_WORKSPACE_INVALID")
	artifactParts := strings.Split(entry.Artifact, "/")
	if len(artifactParts) != 2 || artifactParts[0] != "apps" {
		return invalid
	}
	artifactBase := artifactParts[1]
	artifactDir := entry.Platform == "ios"
	err := filepath.WalkDir(root, func(name string, directory fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if relative == "." {
			return nil
		}
		allowed := false
		switch relative {
		case labExampleManifest, labExampleConfig, labExampleCase:
			allowed = !directory.IsDir()
		case "cases", "apps":
			allowed = directory.IsDir()
		case path.Join("apps", artifactBase):
			allowed = directory.IsDir() == artifactDir
		default:
			if artifactDir && strings.HasPrefix(relative, path.Join("apps", artifactBase)+"/") {
				allowed = true
			}
		}
		if !allowed {
			return invalid
		}
		return nil
	})
	return err
}
