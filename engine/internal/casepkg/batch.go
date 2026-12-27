package casepkg

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

type installPlan struct {
	path   string
	target string
	raw    []byte
	digest string
}

type desiredFile struct {
	installPlan
	destination string
	baseline    string
}

type fileSnapshot struct {
	path    string
	existed bool
	raw     []byte
	mode    fs.FileMode
}

type fileWrite struct {
	target        string
	destination   string
	path          string
	raw           []byte
	digest        string
	currentDigest string
	baseline      string
	owned         bool
	snapshot      fileSnapshot
}

type fileDelete struct {
	target      string
	destination string
	snapshot    fileSnapshot
}

type recordWrite struct {
	record      InstallRecord
	destination string
}

type recordDelete struct {
	destination string
}

type batchTransaction struct {
	root         string
	snapshots    map[string]fileSnapshot
	touched      map[string]bool
	touchedOrder []string
	createdDirs  []string
}

// LockFiles serializes case edits with package conflict checks, writes and
// rollback. Lock the workspace directory since package files are replaced by
// rename and a lock on an individual file would stay on the old inode.
func LockFiles(workspace string) (*os.File, error) {
	dir, err := os.Open(workspace)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

// ApplyBatch with a nil commit previews conflicts without changing files.
func ApplyBatch(workspaceRoot string, packageDirs []string, removeIDs []string, commit func() error) error {
	workspace, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		return err
	}
	info, err := os.Stat(workspace)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return invalid("WORKSPACE_ROOT_NOT_DIRECTORY", workspaceRoot)
	}
	if len(packageDirs) == 0 && len(removeIDs) == 0 {
		if commit == nil {
			return nil
		}
		return commit()
	}
	if commit != nil {
		lock, err := LockFiles(workspace)
		if err != nil {
			return err
		}
		defer lock.Close()
	}

	records := map[string]InstallRecord{}
	excluded := map[string]bool{}
	removeOrder := make([]string, 0, len(removeIDs))
	for _, caseID := range removeIDs {
		if !stableIDPattern.MatchString(caseID) {
			return invalid("CASE_ID_INVALID", caseID)
		}
		if excluded[caseID] {
			continue
		}
		record, err := readInstallRecord(workspace, caseID)
		if err != nil {
			return err
		}
		records[caseID] = record
		excluded[caseID] = true
		removeOrder = append(removeOrder, caseID)
	}

	desired := map[string]*desiredFile{}
	installedRecords := make([]InstallRecord, 0, len(packageDirs))
	for _, packageDir := range packageDirs {
		manifest, plans, err := readInstallPlans(packageDir)
		if err != nil {
			return err
		}
		caseID := manifest.ID
		if excluded[caseID] {
			return invalid("CASE_ID_DUPLICATE", caseID)
		}
		excluded[caseID] = true

		record, recordErr := readInstallRecord(workspace, caseID)
		if recordErr != nil && !errors.Is(recordErr, os.ErrNotExist) {
			return recordErr
		}
		if recordErr == nil {
			records[caseID] = record
		}

		seen := map[string]string{}
		for _, item := range plans {
			if other, exists := seen[item.target]; exists {
				return invalid("CASE_FILE_TARGET_DUPLICATE", other+" and "+item.path)
			}
			seen[item.target] = item.path
			destination, err := safePackageDestination(workspace, item.target)
			if err != nil {
				return err
			}
			baseline := ""
			if recordErr == nil {
				baseline = recordTargetDigest(record, item.target)
			}
			if existing, exists := desired[item.target]; exists {
				if !bytes.Equal(existing.raw, item.raw) {
					return invalid("CASE_FILE_TARGET_CONFLICT", item.target)
				}
				if existing.baseline == "" {
					existing.baseline = baseline
				}
				continue
			}
			desired[item.target] = &desiredFile{
				installPlan: item,
				destination: destination,
				baseline:    baseline,
			}
		}

		newRecord := InstallRecord{
			CaseID:         caseID,
			Files:          make([]InstallFile, 0, len(manifest.Files)),
			ManifestTarget: plans[len(plans)-1].target,
			ManifestDigest: plans[len(plans)-1].digest,
		}
		for index := range manifest.Files {
			newRecord.Files = append(newRecord.Files, InstallFile{
				Target: plans[index].target,
				Digest: plans[index].digest,
			})
		}
		installedRecords = append(installedRecords, newRecord)
	}

	oldOwnerDigests := map[string][]string{}
	recordIDs := make([]string, 0, len(records))
	for caseID := range records {
		recordIDs = append(recordIDs, caseID)
	}
	slices.Sort(recordIDs)
	for _, caseID := range recordIDs {
		record := records[caseID]
		for _, item := range record.Files {
			if _, err := safePackageDestination(workspace, item.Target); err != nil {
				return err
			}
			oldOwnerDigests[item.Target] = append(oldOwnerDigests[item.Target], item.Digest)
		}
		if _, err := safePackageDestination(workspace, record.ManifestTarget); err != nil {
			return err
		}
		oldOwnerDigests[record.ManifestTarget] = append(oldOwnerDigests[record.ManifestTarget], record.ManifestDigest)
	}

	desiredTargets := make([]string, 0, len(desired))
	for target := range desired {
		desiredTargets = append(desiredTargets, target)
	}
	slices.Sort(desiredTargets)

	writes := []fileWrite{}
	conflicts := []Conflict{}
	needsReferences := false
	for _, target := range desiredTargets {
		item := desired[target]
		raw, mode, exists, err := readRegularFile(item.destination)
		if err != nil {
			return err
		}
		if !exists {
			writes = append(writes, fileWrite{
				target:      target,
				destination: item.destination,
				path:        item.path,
				raw:         item.raw,
				digest:      item.digest,
				baseline:    item.baseline,
				snapshot:    fileSnapshot{path: item.destination},
			})
			continue
		}
		currentDigest := fileDigest(raw)
		if currentDigest == item.digest {
			continue
		}
		if matchesBaselines(oldOwnerDigests[target], currentDigest) {
			writes = append(writes, fileWrite{
				target:        target,
				destination:   item.destination,
				path:          item.path,
				raw:           item.raw,
				digest:        item.digest,
				currentDigest: currentDigest,
				baseline:      item.baseline,
				owned:         true,
				snapshot: fileSnapshot{
					path:    item.destination,
					existed: true,
					raw:     raw,
					mode:    mode,
				},
			})
			needsReferences = true
			continue
		}
		conflicts = append(conflicts, Conflict{
			Path:           item.path,
			Target:         target,
			BaselineDigest: item.baseline,
			LocalDigest:    currentDigest,
			UpstreamDigest: item.digest,
		})
	}
	if len(conflicts) > 0 {
		return conflictError(conflicts)
	}

	deleteTargets := map[string]bool{}
	for _, record := range records {
		for _, item := range record.Files {
			if _, wanted := desired[item.Target]; !wanted {
				deleteTargets[item.Target] = true
			}
		}
		if _, wanted := desired[record.ManifestTarget]; !wanted {
			deleteTargets[record.ManifestTarget] = true
		}
	}
	deleteNames := make([]string, 0, len(deleteTargets))
	for target := range deleteTargets {
		deleteNames = append(deleteNames, target)
	}
	slices.Sort(deleteNames)

	deletes := []fileDelete{}
	for _, target := range deleteNames {
		destination, err := safePackageDestination(workspace, target)
		if err != nil {
			return err
		}
		info, err := os.Stat(destination)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(destination)
		if err != nil {
			return err
		}
		if !matchesBaselines(oldOwnerDigests[target], fileDigest(raw)) {
			continue
		}
		deletes = append(deletes, fileDelete{
			target:      target,
			destination: destination,
			snapshot: fileSnapshot{
				path:    destination,
				existed: true,
				raw:     raw,
				mode:    info.Mode(),
			},
		})
		needsReferences = true
	}

	if needsReferences {
		references, err := installedReferences(workspace, excluded)
		if err != nil {
			return err
		}
		filteredWrites := writes[:0]
		for _, write := range writes {
			if write.owned && references[write.target] {
				conflicts = append(conflicts, Conflict{
					Path:           write.path,
					Target:         write.target,
					BaselineDigest: write.baseline,
					LocalDigest:    write.currentDigest,
					UpstreamDigest: write.digest,
				})
				continue
			}
			filteredWrites = append(filteredWrites, write)
		}
		writes = filteredWrites
		filteredDeletes := deletes[:0]
		for _, deletion := range deletes {
			if references[deletion.target] {
				continue
			}
			filteredDeletes = append(filteredDeletes, deletion)
		}
		deletes = filteredDeletes
	}
	if len(conflicts) > 0 {
		return conflictError(conflicts)
	}

	if commit == nil {
		return nil
	}
	snapshots := map[string]fileSnapshot{}
	order := make([]string, 0, len(writes)+len(deletes)+len(installedRecords)+len(removeOrder))
	addSnapshot := func(snapshot fileSnapshot) error {
		if _, exists := snapshots[snapshot.path]; exists {
			return invalid("CASE_FILE_TARGET_DUPLICATE", snapshot.path)
		}
		snapshots[snapshot.path] = snapshot
		order = append(order, snapshot.path)
		return nil
	}
	for _, write := range writes {
		if err := addSnapshot(write.snapshot); err != nil {
			return err
		}
	}
	for _, deletion := range deletes {
		if err := addSnapshot(deletion.snapshot); err != nil {
			return err
		}
	}

	recordWrites := make([]recordWrite, 0, len(installedRecords))
	for _, record := range installedRecords {
		destination, err := safeDestination(workspace, installRecordPath(workspace, record.CaseID))
		if err != nil {
			return err
		}
		snapshot, err := captureFileSnapshot(destination)
		if err != nil {
			return err
		}
		if err := addSnapshot(snapshot); err != nil {
			return err
		}
		recordWrites = append(recordWrites, recordWrite{record: record, destination: destination})
	}
	recordDeletes := make([]recordDelete, 0, len(removeOrder))
	for _, caseID := range removeOrder {
		destination, err := safeDestination(workspace, installRecordPath(workspace, caseID))
		if err != nil {
			return err
		}
		snapshot, err := captureFileSnapshot(destination)
		if err != nil {
			return err
		}
		if err := addSnapshot(snapshot); err != nil {
			return err
		}
		recordDeletes = append(recordDeletes, recordDelete{destination: destination})
	}

	tx := &batchTransaction{
		root:      workspace,
		snapshots: snapshots,
		touched:   map[string]bool{},
	}
	if err := tx.apply(writes, deletes, recordWrites, recordDeletes); err != nil {
		return withRollbackError(err, tx.rollback())
	}
	if err := commit(); err != nil {
		return withRollbackError(err, tx.rollback())
	}
	return nil
}

func readInstallPlans(packageDir string) (Manifest, []installPlan, error) {
	manifest, err := LoadManifest(packageDir)
	if err != nil {
		return Manifest{}, nil, err
	}
	packageRoot, err := filepath.EvalSymlinks(packageDir)
	if err != nil {
		return Manifest{}, nil, err
	}
	manifestRaw, err := readWithinRoot(packageRoot, ManifestName)
	if err != nil {
		return Manifest{}, nil, err
	}
	plans := make([]installPlan, 0, len(manifest.Files)+1)
	for _, item := range manifest.Files {
		relative, err := cleanRelativePath(item.Path)
		if err != nil {
			return Manifest{}, nil, invalid("CASE_FILE_PATH_INVALID", item.Path)
		}
		target, err := cleanWorkspaceTarget(item.Target)
		if err != nil {
			return Manifest{}, nil, invalid("CASE_FILE_TARGET_INVALID", item.Target)
		}
		raw, err := readWithinRoot(packageRoot, relative)
		if err != nil {
			return Manifest{}, nil, err
		}
		plans = append(plans, installPlan{
			path: relative, target: target, raw: raw, digest: fileDigest(raw),
		})
	}
	plans = append(plans, installPlan{
		path:   ManifestName,
		target: path.Join("cases", manifest.ID, ManifestName),
		raw:    manifestRaw,
		digest: fileDigest(manifestRaw),
	})
	return manifest, plans, nil
}

func recordTargetDigest(record InstallRecord, target string) string {
	if record.ManifestTarget == target {
		return record.ManifestDigest
	}
	for _, item := range record.Files {
		if item.Target == target {
			return item.Digest
		}
	}
	return ""
}

func matchesBaselines(baselines []string, digest string) bool {
	if len(baselines) == 0 {
		return false
	}
	for _, baseline := range baselines {
		if baseline != digest {
			return false
		}
	}
	return true
}

func readRegularFile(destination string) ([]byte, fs.FileMode, bool, error) {
	info, err := os.Stat(destination)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, false, invalid("CASE_FILE_TARGET_NOT_FILE", destination)
	}
	raw, err := os.ReadFile(destination)
	if err != nil {
		return nil, 0, false, err
	}
	return raw, info.Mode(), true, nil
}

func captureFileSnapshot(destination string) (fileSnapshot, error) {
	raw, mode, exists, err := readRegularFile(destination)
	if err != nil {
		return fileSnapshot{}, err
	}
	return fileSnapshot{
		path: destination, existed: exists, raw: raw, mode: mode,
	}, nil
}

func conflictError(conflicts []Conflict) error {
	slices.SortFunc(conflicts, func(a, b Conflict) int {
		if a.Target != b.Target {
			return strings.Compare(a.Target, b.Target)
		}
		return strings.Compare(a.Path, b.Path)
	})
	return &ConflictError{Conflicts: append([]Conflict(nil), conflicts...)}
}

func (tx *batchTransaction) apply(writes []fileWrite, deletes []fileDelete, recordWrites []recordWrite, recordDeletes []recordDelete) error {
	for _, write := range writes {
		mode := fs.FileMode(0644)
		if write.snapshot.existed {
			mode = write.snapshot.mode
		}
		if err := tx.writeFile(write.destination, write.raw, mode); err != nil {
			return err
		}
		tx.markTouched(write.destination)
	}
	for _, deletion := range deletes {
		if err := os.Remove(deletion.destination); err != nil {
			return err
		}
		tx.markTouched(deletion.destination)
		pruneEmptyParents(tx.root, filepath.Dir(deletion.destination), filepath.Join(tx.root, "cases"))
	}
	for _, record := range recordWrites {
		if err := tx.ensureDir(filepath.Dir(record.destination)); err != nil {
			return err
		}
		if err := writeInstallRecord(tx.root, record.record); err != nil {
			return err
		}
		tx.markTouched(record.destination)
	}
	for _, record := range recordDeletes {
		err := os.Remove(record.destination)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		tx.markTouched(record.destination)
		pruneEmptyParents(tx.root, filepath.Dir(record.destination), filepath.Join(tx.root, ".vilox", "casepkg"))
	}
	return nil
}

func (tx *batchTransaction) markTouched(destination string) {
	if tx.touched[destination] {
		return
	}
	tx.touched[destination] = true
	tx.touchedOrder = append(tx.touchedOrder, destination)
}

func (tx *batchTransaction) writeFile(destination string, raw []byte, mode fs.FileMode) error {
	if err := tx.ensureDir(filepath.Dir(destination)); err != nil {
		return err
	}
	return writeFileAtomic(destination, raw, mode)
}

func writeFileAtomic(destination string, raw []byte, mode fs.FileMode) error {
	temp, err := os.CreateTemp(filepath.Dir(destination), ".vilox-install-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(raw); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Chmod(mode); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, destination)
}

func (tx *batchTransaction) ensureDir(directory string) error {
	missing := []string{}
	current := directory
	for {
		info, err := os.Stat(current)
		if err == nil {
			if !info.IsDir() {
				return invalid("CASE_TARGET_PARENT_INVALID", current)
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		missing = append(missing, current)
		parent := filepath.Dir(current)
		if parent == current {
			return invalid("CASE_TARGET_PARENT_INVALID", current)
		}
		current = parent
	}
	for index := len(missing) - 1; index >= 0; index-- {
		if err := os.Mkdir(missing[index], 0755); err != nil {
			return err
		}
		tx.createdDirs = append(tx.createdDirs, missing[index])
	}
	return nil
}

func (tx *batchTransaction) rollback() error {
	var errs []error
	for index := len(tx.touchedOrder) - 1; index >= 0; index-- {
		snapshot := tx.snapshots[tx.touchedOrder[index]]
		if snapshot.existed {
			if err := os.MkdirAll(filepath.Dir(snapshot.path), 0755); err != nil {
				errs = append(errs, err)
				continue
			}
			if err := writeFileAtomic(snapshot.path, snapshot.raw, snapshot.mode); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err := os.Remove(snapshot.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	for index := len(tx.createdDirs) - 1; index >= 0; index-- {
		_ = os.Remove(tx.createdDirs[index])
	}
	return errors.Join(errs...)
}

func withRollbackError(primary, rollback error) error {
	if rollback == nil {
		return primary
	}
	return errors.Join(primary, rollback)
}
