package publish

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"unicode/utf8"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/extensions"
)

func TargetSource(source extensions.GitSource, ref contracts.CatalogEntryRef) (contracts.CatalogSource, error) {
	if !source.Supports(ref.Kind) || source.Publish == "" {
		return contracts.CatalogSource{}, errors.New("PUBLISH_TARGET_SOURCE_NOT_FOUND")
	}
	if !entryIDPattern.MatchString(ref.EntryID) {
		return contracts.CatalogSource{}, errors.New("PUBLISH_ENTRY_ID_INVALID")
	}
	return contracts.CatalogSource{
		SourceID: source.ID, Kind: ref.Kind, Repository: source.Repository,
		Branch: source.Ref, Publish: source.Publish, Enabled: true,
		ManifestPath: extensions.CatalogManifestPath(ref.Kind, source.DirectoryFor(ref.Kind), ref.EntryID),
	}, nil
}

func (input Input) withTarget(target contracts.CatalogSource) (Input, error) {
	input.Files = append([]File(nil), input.Files...)
	for index := range input.Files {
		filePath, err := cleanPath(input.Files[index].Path)
		if err != nil {
			return Input{}, err
		}
		input.Files[index].Path = path.Join(path.Dir(target.ManifestPath), filePath)
	}
	return input, nil
}

func CasePackageInput(result casepkg.PackageResult) (Input, error) {
	if result.Manifest.ID == "" || result.Dir == "" {
		return Input{}, errors.New("PUBLISH_CASE_PACKAGE_INVALID")
	}
	files := make([]File, 0, len(result.Manifest.Files)+1)
	manifestRaw, err := os.ReadFile(filepath.Join(result.Dir, casepkg.ManifestName))
	if err != nil {
		return Input{}, err
	}
	files = append(files, contentFile(casepkg.ManifestName, manifestRaw))
	for _, item := range result.Manifest.Files {
		raw, err := os.ReadFile(filepath.Join(result.Dir, filepath.FromSlash(item.Path)))
		if err != nil {
			return Input{}, err
		}
		files = append(files, contentFile(item.Path, raw))
	}
	return Input{
		Kind:    KindCase,
		EntryID: result.Manifest.ID,
		Files:   files,
	}, nil
}

func PluginDirectoryInput(entryID, root string) (Input, error) {
	files, err := directoryFiles(root)
	if err != nil {
		return Input{}, err
	}
	return Input{Kind: KindPlugin, EntryID: entryID, Files: files}, nil
}

func ResourceInput(entryID string, content []byte) (Input, error) {
	if !json.Valid(content) {
		return Input{}, errors.New("PUBLISH_RESOURCE_INVALID")
	}
	return Input{
		Kind:    KindResource,
		EntryID: entryID,
		Files:   []File{contentFile("asset.json", content)},
	}, nil
}

func directoryFiles(root string) ([]File, error) {
	files := []File{}
	err := filepath.WalkDir(root, func(filePath string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if filePath != root && entry.Name() == ".git" {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return fmt.Errorf("PUBLISH_FILE_PATH_INVALID: %s", filePath)
		}
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, filePath)
		if err != nil {
			return err
		}
		files = append(files, contentFile(filepath.ToSlash(relative), raw))
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("PUBLISH_FILES_REQUIRED")
	}
	return files, nil
}

func contentFile(filePath string, content []byte) File {
	file := File{Path: filePath, Content: content, Encoding: "text"}
	if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
		file.Encoding = "base64"
	}
	return file
}
