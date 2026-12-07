package casepkg

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type installPlan struct {
	path   string
	target string
	raw    []byte
	digest string
}

func Install(packageDir, workspaceRoot string) (InstallResult, error) {
	manifest, err := LoadManifest(packageDir)
	if err != nil {
		return InstallResult{}, err
	}
	packageRoot, err := filepath.EvalSymlinks(packageDir)
	if err != nil {
		return InstallResult{}, err
	}
	workspace, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		return InstallResult{}, err
	}
	info, err := os.Stat(workspace)
	if err != nil {
		return InstallResult{}, err
	}
	if !info.IsDir() {
		return InstallResult{}, invalid("WORKSPACE_ROOT_NOT_DIRECTORY", workspaceRoot)
	}

	manifestRaw, err := readWithinRoot(packageRoot, ManifestName)
	if err != nil {
		return InstallResult{}, err
	}
	plans := make([]installPlan, 0, len(manifest.Files)+1)
	for _, item := range manifest.Files {
		raw, err := readWithinRoot(packageRoot, item.Path)
		if err != nil {
			return InstallResult{}, err
		}
		plans = append(plans, installPlan{
			path: item.Path, target: item.Target, raw: raw, digest: fileDigest(raw),
		})
	}
	manifestTarget := path.Join("cases", manifest.ID, ManifestName)
	plans = append(plans, installPlan{
		path: ManifestName, target: manifestTarget, raw: manifestRaw, digest: fileDigest(manifestRaw),
	})

	record, recordErr := readInstallRecord(workspace, manifest.ID)
	if recordErr != nil && !errors.Is(recordErr, os.ErrNotExist) {
		return InstallResult{}, recordErr
	}
	recordExists := recordErr == nil
	baselineFiles := map[string]string{}
	for _, item := range record.Files {
		baselineFiles[item.Target] = item.Digest
	}
	seen := map[string]string{}
	result := InstallResult{CaseID: manifest.ID, Installed: []string{}, Reused: []string{}, Conflicts: []Conflict{}}
	for _, item := range plans {
		if other, exists := seen[item.target]; exists {
			return result, invalid("CASE_FILE_TARGET_DUPLICATE", other+" and "+item.path)
		}
		seen[item.target] = item.path
		destination, err := safeDestination(workspace, item.target)
		if err != nil {
			return result, err
		}
		existing, err := os.ReadFile(destination)
		switch {
		case err == nil:
			existingDigest := fileDigest(existing)
			baselineDigest := baselineFiles[item.target]
			if item.target == manifestTarget && recordExists {
				baselineDigest = record.ManifestDigest
			}
			if existingDigest == item.digest {
				result.Reused = append(result.Reused, item.target)
			} else if recordExists && existingDigest == baselineDigest {
				result.Installed = append(result.Installed, item.target)
			} else {
				result.Conflicts = append(result.Conflicts, Conflict{
					Path: item.path, Target: item.target, BaselineDigest: baselineDigest,
					LocalDigest: existingDigest, UpstreamDigest: item.digest,
				})
			}
		case errors.Is(err, os.ErrNotExist):
			result.Installed = append(result.Installed, item.target)
		default:
			return result, err
		}
	}
	if len(result.Conflicts) > 0 {
		sortStrings(result.Installed)
		sortStrings(result.Reused)
		slices.SortFunc(result.Conflicts, func(a, b Conflict) int {
			return strings.Compare(a.Target, b.Target)
		})
		return result, &ConflictError{Conflicts: append([]Conflict(nil), result.Conflicts...)}
	}

	written := []string{}
	for _, item := range plans {
		destination, err := safeDestination(workspace, item.target)
		if err != nil || slices.Contains(result.Reused, item.target) {
			if err != nil {
				return result, err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0755); err != nil {
			removeWritten(workspace, written)
			return result, err
		}
		if err := os.WriteFile(destination, item.raw, 0644); err != nil {
			removeWritten(workspace, written)
			return result, err
		}
		written = append(written, item.target)
	}

	record = InstallRecord{
		CaseID: manifest.ID, Files: []InstallFile{},
		ManifestTarget: manifestTarget, ManifestDigest: fileDigest(manifestRaw),
	}
	for index, item := range manifest.Files {
		record.Files = append(record.Files, InstallFile{Target: item.Target, Digest: plans[index].digest})
	}
	if err := writeInstallRecord(workspace, record); err != nil {
		removeWritten(workspace, written)
		return result, err
	}
	sortStrings(result.Installed)
	sortStrings(result.Reused)
	return result, nil
}

func Remove(workspaceRoot, caseID string) (RemoveResult, error) {
	if !stableIDPattern.MatchString(caseID) {
		return RemoveResult{}, invalid("CASE_ID_INVALID", caseID)
	}
	workspace, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		return RemoveResult{}, err
	}
	record, err := readInstallRecord(workspace, caseID)
	if err != nil {
		return RemoveResult{}, err
	}
	references, err := installedReferences(workspace, caseID)
	if err != nil {
		return RemoveResult{}, err
	}
	result := RemoveResult{CaseID: caseID, Removed: []string{}, Kept: []string{}}
	for _, item := range record.Files {
		destination, err := safeDestination(workspace, item.Target)
		if err != nil {
			return result, err
		}
		raw, err := os.ReadFile(destination)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			result.Kept = append(result.Kept, item.Target)
			continue
		}
		modified := fileDigest(raw) != item.Digest
		if modified || references[item.Target] {
			result.Kept = append(result.Kept, item.Target)
			continue
		}
		if err := os.Remove(destination); err != nil {
			return result, err
		}
		result.Removed = append(result.Removed, item.Target)
		pruneEmptyParents(workspace, filepath.Dir(destination), filepath.Join(workspace, "cases"))
	}
	manifestDestination, err := safeDestination(workspace, record.ManifestTarget)
	if err != nil {
		return result, err
	}
	raw, err := os.ReadFile(manifestDestination)
	if err == nil {
		if fileDigest(raw) == record.ManifestDigest {
			if err := os.Remove(manifestDestination); err != nil {
				return result, err
			}
			result.Removed = append(result.Removed, record.ManifestTarget)
			pruneEmptyParents(workspace, filepath.Dir(manifestDestination), filepath.Join(workspace, "cases"))
		} else {
			result.Kept = append(result.Kept, record.ManifestTarget)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	recordDestination, err := safeDestination(workspace, installRecordPath(workspace, caseID))
	if err != nil {
		return result, err
	}
	if err := os.Remove(recordDestination); err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	pruneEmptyParents(workspace, filepath.Dir(recordDestination), filepath.Join(workspace, ".vilox", "casepkg"))
	sortStrings(result.Removed)
	sortStrings(result.Kept)
	return result, nil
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
	return record, nil
}

func installedReferences(root, exceptCaseID string) (map[string]bool, error) {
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
		if manifest.ID == exceptCaseID {
			return nil
		}
		for _, item := range manifest.Files {
			references[item.Target] = true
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
		if record.CaseID == exceptCaseID {
			continue
		}
		for _, item := range record.Files {
			references[item.Target] = true
		}
	}
	return references, nil
}

func removeWritten(root string, targets []string) {
	for _, target := range targets {
		destination, err := safeDestination(root, target)
		if err == nil {
			_ = os.Remove(destination)
			pruneEmptyParents(root, filepath.Dir(destination), filepath.Join(root, "cases"))
		}
	}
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

func sortStrings(values []string) {
	slices.Sort(values)
}
