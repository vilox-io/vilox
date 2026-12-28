package casepkg

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func safePackageDestination(root, target string) (string, error) {
	clean, err := cleanWorkspaceTarget(target)
	if err != nil {
		return "", invalid("CASE_FILE_TARGET_INVALID", target)
	}
	if clean == ".vilox" || strings.HasPrefix(clean, ".vilox/") {
		return "", invalid("CASE_FILE_TARGET_INVALID", target)
	}
	return safeDestination(root, clean)
}

func safeDestination(root, target string) (string, error) {
	clean, err := cleanWorkspaceTarget(target)
	if err != nil {
		return "", invalid("CASE_FILE_TARGET_INVALID", target)
	}
	destination := filepath.Join(root, filepath.FromSlash(clean))
	check := filepath.Dir(destination)
	for {
		info, err := os.Lstat(check)
		if err == nil {
			if !info.IsDir() {
				return "", invalid("CASE_TARGET_PARENT_INVALID", check)
			}
			realParent, err := filepath.EvalSymlinks(check)
			if err != nil {
				return "", err
			}
			relative, err := filepath.Rel(root, realParent)
			if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				return "", invalid("CASE_FILE_TARGET_ESCAPES_WORKSPACE", target)
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		next := filepath.Dir(check)
		if next == check {
			return "", invalid("CASE_FILE_TARGET_INVALID", target)
		}
		check = next
	}
	if info, err := os.Lstat(destination); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return "", invalid("CASE_FILE_TARGET_SYMLINK", target)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return destination, nil
}

func installRecordPath(root, caseID string) string {
	return path.Join(".vilox", "casepkg", "installs", caseID+".json")
}

func writeInstallRecord(root string, record InstallRecord) error {
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	recordTarget := installRecordPath(root, record.CaseID)
	recordPath, err := safeDestination(root, recordTarget)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(recordPath), 0755); err != nil {
		return err
	}
	recordPath, err = safeDestination(root, recordTarget)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(recordPath), ".install-*.json")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(raw); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, recordPath)
}

// IsInstalled distinguishes a catalog-managed package from a local source
// package. An invalid receipt must not grant local authoring permissions.
func IsInstalled(root, caseID string) (bool, error) {
	_, err := readInstallRecord(root, caseID)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func readInstallRecord(root, caseID string) (InstallRecord, error) {
	recordPath, err := safeDestination(root, installRecordPath(root, caseID))
	if err != nil {
		return InstallRecord{}, err
	}
	raw, err := os.ReadFile(recordPath)
	if err != nil {
		return InstallRecord{}, err
	}
	var record InstallRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return InstallRecord{}, err
	}
	if record.CaseID != caseID {
		return InstallRecord{}, invalid("CASE_INSTALL_RECORD_INVALID", caseID)
	}
	if err := normalizeRecordTargets(&record); err != nil {
		return InstallRecord{}, err
	}
	return record, nil
}

func normalizeRecordTargets(record *InstallRecord) error {
	manifestTarget, err := cleanWorkspaceTarget(record.ManifestTarget)
	if err != nil {
		return invalid("CASE_FILE_TARGET_INVALID", record.ManifestTarget)
	}
	record.ManifestTarget = manifestTarget
	for index := range record.Files {
		target, err := cleanWorkspaceTarget(record.Files[index].Target)
		if err != nil {
			return invalid("CASE_FILE_TARGET_INVALID", record.Files[index].Target)
		}
		record.Files[index].Target = target
	}
	return nil
}

func installedReferences(root string, excluded map[string]bool) (map[string]bool, error) {
	references := map[string]bool{}
	casesRoot := filepath.Join(root, "cases")
	err := filepath.WalkDir(casesRoot, func(file string, entry fs.DirEntry, walkErr error) error {
		if errors.Is(walkErr, os.ErrNotExist) {
			return fs.SkipAll
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || entry.Name() != ManifestName {
			return nil
		}
		manifest, err := LoadManifest(filepath.Dir(file))
		if err != nil {
			return err
		}
		if excluded[manifest.ID] {
			return nil
		}
		relative, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		references[filepath.ToSlash(relative)] = true
		for _, item := range manifest.Files {
			target, err := cleanWorkspaceTarget(item.Target)
			if err != nil {
				return invalid("CASE_FILE_TARGET_INVALID", item.Target)
			}
			references[target] = true
		}
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	recordsDir, err := safeDestination(root, path.Join(".vilox", "casepkg", "installs"))
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(recordsDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(recordsDir, entry.Name()))
		if err != nil {
			return nil, err
		}
		var record InstallRecord
		if err := json.Unmarshal(raw, &record); err != nil {
			return nil, err
		}
		if err := normalizeRecordTargets(&record); err != nil {
			return nil, err
		}
		if excluded[record.CaseID] {
			continue
		}
		references[record.ManifestTarget] = true
		for _, item := range record.Files {
			references[item.Target] = true
		}
	}
	return references, nil
}

func pruneEmptyParents(root, start, stop string) {
	stop, _ = filepath.Abs(stop)
	start, _ = filepath.Abs(start)
	for start != stop && strings.HasPrefix(start, stop+string(filepath.Separator)) {
		entries, err := os.ReadDir(start)
		if err != nil || len(entries) != 0 {
			return
		}
		if err := os.Remove(start); err != nil {
			return
		}
		start = filepath.Dir(start)
	}
}
