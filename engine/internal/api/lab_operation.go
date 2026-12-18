package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/authz"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const (
	labWorkspaceName      = "Lab"
	labApplicationID      = "lab"
	labExampleManifest    = "example.json"
	labExampleConfig      = "vilox.config.ts"
	labExampleCase        = "cases/first-run.vilox.ts"
	labInstallRecordPath  = ".vilox/lab-install.json"
	labInstallMetadataMax = 1 << 20
)

type labInstalledPlatform struct {
	AppID         string `json:"appId"`
	Artifact      string `json:"artifact"`
	ArchiveSHA256 string `json:"archiveSha256"`
}

type labInstallRecord struct {
	Version   string                          `json:"version"`
	Tag       string                          `json:"tag"`
	Case      string                          `json:"case"`
	Platforms map[string]labInstalledPlatform `json:"platforms"`
}

type labPreparedPlatform struct {
	platform     string
	entry        labInstalledPlatform
	artifactPath string
	configBlock  string
}

type labInstallRequest struct {
	platforms   []string
	version     string
	workspaceID string
}

type labWorkspaceState struct {
	workspace   contracts.Workspace
	found       bool
	record      labInstallRecord
	recordFound bool
	platforms   map[string]labInstalledPlatform
}

func (s *Server) labOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	switch r.Method {
	case "lab.install":
		return s.labInstall(ctx, p, r)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func parseLabInstallRequest(r contracts.APIRequest) (labInstallRequest, error) {
	var request labInstallRequest
	rawPlatforms, exists := r.Params["platforms"]
	if !exists || rawPlatforms == nil {
		return request, errors.New("LAB_PLATFORMS_REQUIRED")
	}
	platforms, err := decodeParams[[]string](rawPlatforms)
	if err != nil {
		return request, errors.New("LAB_PLATFORMS_INVALID")
	}
	if len(platforms) == 0 {
		return request, errors.New("LAB_PLATFORMS_REQUIRED")
	}
	requested := map[string]bool{}
	for _, platform := range platforms {
		if !isLabPlatform(platform) {
			return request, errors.New("LAB_PLATFORMS_INVALID")
		}
		requested[platform] = true
	}
	for _, platform := range labPlatformOrder {
		if requested[platform] {
			request.platforms = append(request.platforms, platform)
		}
	}
	if raw, exists := r.Params["version"]; exists && raw != nil {
		version, ok := raw.(string)
		if !ok || !validLabVersion(version) {
			return request, errors.New("LAB_VERSION_INVALID")
		}
		request.version = version
	}
	target := r.WorkspaceID
	if target != "" && strings.TrimSpace(target) != target {
		return request, errors.New("WORKSPACE_ID_INVALID")
	}
	if raw, exists := r.Params["workspaceId"]; exists && raw != nil {
		value, ok := raw.(string)
		if !ok {
			return request, errors.New("WORKSPACE_ID_INVALID")
		}
		if value != "" {
			if strings.TrimSpace(value) != value {
				return request, errors.New("WORKSPACE_ID_INVALID")
			}
			if target != "" && target != value {
				return request, errors.New("WORKSPACE_ID_MISMATCH")
			}
			target = value
		}
	}
	request.workspaceID = target
	return request, nil
}

func (s *Server) labInstall(ctx context.Context, p authz.Principal, r contracts.APIRequest) (contracts.LabInstallResult, error) {
	request, err := parseLabInstallRequest(r)
	if err != nil {
		return contracts.LabInstallResult{}, err
	}
	initial, err := s.loadLabWorkspaceState(ctx, p, request.workspaceID)
	if err != nil {
		return contracts.LabInstallResult{}, err
	}
	if initial.found {
		busy, err := s.workspaceBusy(ctx, initial.workspace.WorkspaceID)
		if err != nil {
			return contracts.LabInstallResult{}, err
		}
		if busy {
			return contracts.LabInstallResult{}, errors.New("WORKSPACE_BUSY")
		}
	}
	casePresent := false
	if initial.found {
		raw, present, err := readLabRegularFile(initial.workspace.Root, labExampleCase, maxLabCaseBytes)
		if err != nil {
			return contracts.LabInstallResult{}, fmt.Errorf("LAB_CASE_INVALID: %w", err)
		}
		casePresent = present && len(bytes.TrimSpace(raw)) > 0
	}
	existingVersion := ""
	if initial.found && initial.recordFound {
		existingVersion = initial.record.Version
	}
	fetchVersion := request.version
	if fetchVersion == "" && existingVersion != "" {
		fetchVersion = existingVersion
	}
	// Adding a platform keeps the installed Lab release version and existing
	// platforms. An explicit different version replaces every installed
	// platform so a recorded Lab never reports a mixed version.
	wholeUpdate := initial.found && request.version != "" && (!initial.recordFound || request.version != existingVersion)
	targets := append([]string{}, request.platforms...)
	if wholeUpdate {
		for _, platform := range canonicalLabPlatforms(initial.platforms) {
			found := false
			for _, target := range targets {
				if target == platform {
					found = true
					break
				}
			}
			if !found {
				targets = append(targets, platform)
			}
		}
		targets = canonicalLabPlatforms(labPlatformEntries(targets))
	}
	var needed []string
	for _, platform := range targets {
		entry := initial.platforms[platform]
		if !wholeUpdate && initial.found && casePresent &&
			labInstalledPlatformReady(initial.workspace.Root, platform, entry) {
			continue
		}
		needed = append(needed, platform)
	}
	if len(needed) == 0 && initial.found {
		version, tag := "", ""
		if initial.recordFound {
			version, tag = initial.record.Version, initial.record.Tag
		}
		projected, changed := projectLabWorkspace(initial.workspace, initial.platforms, version)
		if !changed {
			return labInstallResult(projected, initial.platforms, version, tag), nil
		}
	}
	var release labReleaseMetadata
	var releaseBase string
	releaseFetched := false
	if len(needed) > 0 {
		release, releaseBase, err = fetchLabRelease(ctx, fetchVersion)
		if err != nil {
			return contracts.LabInstallResult{}, err
		}
		releaseFetched = true
		for _, platform := range needed {
			if _, exists := release.Platforms[platform]; !exists {
				return contracts.LabInstallResult{}, errors.New("LAB_RELEASE_PLATFORM_UNAVAILABLE")
			}
		}
	}
	var prepared []labPreparedPlatform
	var caseData []byte
	if len(needed) > 0 {
		managed := managedWorkspaceRoot(s.Store.Root)
		if err := os.MkdirAll(managed, 0700); err != nil {
			return contracts.LabInstallResult{}, err
		}
		staging, err := os.MkdirTemp(managed, ".lab-install-")
		if err != nil {
			return contracts.LabInstallResult{}, err
		}
		defer os.RemoveAll(staging)
		for _, platform := range needed {
			item, archivedCase, err := prepareLabPlatform(ctx, staging, releaseBase, release.Platforms[platform])
			if err != nil {
				return contracts.LabInstallResult{}, err
			}
			if caseData == nil {
				caseData = archivedCase
			} else if !bytes.Equal(caseData, archivedCase) {
				return contracts.LabInstallResult{}, errors.New("LAB_ARCHIVE_CASE_MISMATCH")
			}
			prepared = append(prepared, item)
		}
	}
	result, backupDir, err := s.commitLabInstall(ctx, p, request, release, releaseFetched, prepared, caseData)
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	if err != nil {
		return contracts.LabInstallResult{}, err
	}
	return result, nil
}

func labInstallResult(workspace contracts.Workspace, entries map[string]labInstalledPlatform, version, tag string) contracts.LabInstallResult {
	return contracts.LabInstallResult{
		Workspace: workspace,
		Version:   version,
		Tag:       tag,
		Platforms: canonicalLabPlatforms(entries),
	}
}

func labPlatformEntries(platforms []string) map[string]labInstalledPlatform {
	entries := make(map[string]labInstalledPlatform, len(platforms))
	for _, platform := range platforms {
		entries[platform] = labInstalledPlatform{}
	}
	return entries
}

func (s *Server) loadLabWorkspaceState(ctx context.Context, p authz.Principal, workspaceID string) (labWorkspaceState, error) {
	var state labWorkspaceState
	if workspaceID != "" {
		workspace, err := s.storedWorkspace(ctx, workspaceID)
		if err != nil {
			return state, err
		}
		if !s.workspaceViewAllowed(ctx, p, workspaceID) {
			return state, store.ErrNotFound
		}
		if !workspace.Managed {
			return state, errors.New("LAB_WORKSPACE_NOT_MANAGED")
		}
		if workspace.ExampleCase == "" {
			return state, errors.New("LAB_WORKSPACE_NOT_EXAMPLE")
		}
		state.workspace = workspace
		state.found = true
	} else {
		workspaces, err := s.allowedWorkspaces(ctx, p)
		if err != nil {
			return state, err
		}
		matches := 0
		for _, workspace := range workspaces {
			if workspace.Managed && workspace.ExampleCase != "" {
				matches++
				state.workspace = workspace
				state.found = true
			}
		}
		if matches > 1 {
			return labWorkspaceState{}, errors.New("WORKSPACE_AMBIGUOUS")
		}
	}
	if !state.found {
		state.platforms = map[string]labInstalledPlatform{}
		return state, nil
	}
	if err := checkManagedRoot(s.Store.Root, state.workspace.Root); err != nil {
		return state, fmt.Errorf("LAB_WORKSPACE_ROOT_INVALID: %w", err)
	}
	record, found, err := readLabInstallRecord(state.workspace.Root)
	if err != nil {
		return state, err
	}
	state.record = record
	state.recordFound = found
	state.platforms = map[string]labInstalledPlatform{}
	if found {
		for platform, entry := range record.Platforms {
			state.platforms[platform] = entry
		}
	}
	for platform, entry := range discoverLabBundledPlatforms(state.workspace.Root, state.workspace.Apps) {
		if _, exists := state.platforms[platform]; !exists {
			state.platforms[platform] = entry
		}
	}
	return state, nil
}

func readLabInstallRecord(root string) (labInstallRecord, bool, error) {
	var record labInstallRecord
	raw, found, err := readLabRegularFile(root, labInstallRecordPath, labInstallMetadataMax)
	if err != nil {
		return record, false, fmt.Errorf("LAB_INSTALL_METADATA_INVALID: %w", err)
	}
	if !found {
		return record, false, nil
	}
	if err := decodeLabJSON(raw, &record); err != nil {
		return record, false, fmt.Errorf("LAB_INSTALL_METADATA_INVALID: %w", err)
	}
	if err := validateLabInstallRecord(record); err != nil {
		return record, false, err
	}
	return record, true, nil
}

func validateLabInstallRecord(record labInstallRecord) error {
	if !validLabVersion(record.Version) || record.Tag != "lab-v"+record.Version ||
		record.Case != labExampleCase || len(record.Platforms) == 0 {
		return errors.New("LAB_INSTALL_METADATA_INVALID")
	}
	for platform, entry := range record.Platforms {
		if !isLabPlatform(platform) || !validLabArtifactPath(platform, entry.Artifact) ||
			!providersValidLabAppID(entry.AppID) {
			return errors.New("LAB_INSTALL_METADATA_INVALID")
		}
		if entry.ArchiveSHA256 != "" && !validLabSHA256(entry.ArchiveSHA256) {
			return errors.New("LAB_INSTALL_METADATA_INVALID")
		}
	}
	return nil
}

func labInstalledPlatformReady(root, platform string, entry labInstalledPlatform) bool {
	if !providersValidLabAppID(entry.AppID) || !validLabArtifactPath(platform, entry.Artifact) {
		return false
	}
	return labArtifactHasContent(root, platform, entry.Artifact)
}

func (s *Server) commitLabInstall(
	ctx context.Context,
	p authz.Principal,
	request labInstallRequest,
	release labReleaseMetadata,
	releaseFetched bool,
	prepared []labPreparedPlatform,
	caseData []byte,
) (contracts.LabInstallResult, string, error) {
	s.mutation.Lock()
	defer s.mutation.Unlock()

	state, err := s.loadLabWorkspaceState(ctx, p, request.workspaceID)
	if err != nil {
		return contracts.LabInstallResult{}, "", err
	}
	if !state.found {
		if request.workspaceID != "" {
			return contracts.LabInstallResult{}, "", store.ErrNotFound
		}
		return s.createLabWorkspaceLocked(ctx, release, releaseFetched, prepared, caseData)
	}

	var updated contracts.Workspace
	var result contracts.LabInstallResult
	var backupDir string
	commit := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		busy, err := s.workspaceBusyWithoutRuns(ctx, state.workspace.WorkspaceID)
		if err != nil {
			return err
		}
		if busy {
			return errors.New("WORKSPACE_BUSY")
		}
		existingRecord, recordFound, err := readLabInstallRecord(state.workspace.Root)
		if err != nil {
			return err
		}
		if recordFound && len(prepared) > 0 && existingRecord.Version != release.Version {
			ready := map[string]bool{}
			for _, item := range prepared {
				ready[item.platform] = true
			}
			for platform := range existingRecord.Platforms {
				if !ready[platform] {
					return errors.New("LAB_INSTALL_CHANGED")
				}
			}
		}
		entries := map[string]labInstalledPlatform{}
		for platform, entry := range state.platforms {
			entries[platform] = entry
		}
		for _, item := range prepared {
			entries[item.platform] = item.entry
		}
		if len(entries) == 0 {
			return errors.New("LAB_INSTALL_EMPTY")
		}
		wholeUpdate := request.version != "" && len(prepared) > 0 &&
			(!recordFound || request.version != existingRecord.Version)

		version, tag := "", ""
		if recordFound {
			version, tag = existingRecord.Version, existingRecord.Tag
		}
		writeRecord := false
		if len(prepared) > 0 {
			switch {
			case wholeUpdate:
				version, tag = release.Version, release.Tag
				writeRecord = true
			case recordFound:
				if releaseFetched && release.Version != existingRecord.Version {
					return errors.New("LAB_INSTALL_CHANGED")
				}
				writeRecord = true
			case len(state.platforms) == 0:
				version, tag = release.Version, release.Tag
				writeRecord = true
			}
		}
		updated, _ = projectLabWorkspace(state.workspace, entries, version)
		if err := validateWorkspace(updated); err != nil {
			return err
		}

		var exampleBytes, configBytes, caseBytes, recordBytes []byte
		if len(prepared) > 0 {
			existingExample, examplePresent, err := readLabRegularFile(state.workspace.Root, labExampleManifest, maxLabReleaseMetadataBytes)
			if err != nil {
				return fmt.Errorf("LAB_EXAMPLE_MANIFEST_INVALID: %w", err)
			}
			mergedExample, exampleChanged, err := mergeLabExampleUpdate(existingExample, examplePresent, updated.Name, entries, prepared)
			if err != nil {
				return err
			}
			if exampleChanged {
				exampleBytes = mergedExample
			}
			existingConfig, configPresent, err := readLabRegularFile(state.workspace.Root, labExampleConfig, maxLabConfigBytes)
			if err != nil {
				return fmt.Errorf("LAB_CONFIG_INVALID: %w", err)
			}
			if !configPresent {
				existingConfig = nil
			}
			mergedConfig, configChanged, err := mergeLabConfig(existingConfig, entries, prepared)
			if err != nil {
				return err
			}
			if configChanged {
				configBytes = mergedConfig
			}
			if caseData != nil {
				existingCase, caseFound, err := readLabRegularFile(state.workspace.Root, labExampleCase, maxLabCaseBytes)
				if err != nil {
					return fmt.Errorf("LAB_CASE_INVALID: %w", err)
				}
				if !caseFound || len(bytes.TrimSpace(existingCase)) == 0 ||
					(wholeUpdate && !bytes.Equal(existingCase, caseData)) {
					caseBytes = caseData
				}
			}

			// A legacy Lab without a marker keeps its existing platforms without
			// claiming they came from this release. Only a clean install or an
			// explicit whole-Lab version update writes a record.
			if writeRecord {
				record := labInstallRecord{
					Version:   version,
					Tag:       tag,
					Case:      labExampleCase,
					Platforms: entries,
				}
				recordBytes, err = renderLabInstallRecord(record)
				if err != nil {
					return err
				}
			}
		}
		backupDir, err = s.applyLabWorkspaceUpdate(
			ctx,
			state.workspace,
			updated,
			prepared,
			caseBytes,
			exampleBytes,
			configBytes,
			recordBytes,
		)
		result = labInstallResult(updated, entries, version, tag)
		return err
	}
	if s.Orchestrator != nil {
		err = s.Orchestrator.WorkspaceExclusive(state.workspace.WorkspaceID, commit)
	} else {
		err = commit()
	}
	if err != nil {
		return contracts.LabInstallResult{}, backupDir, err
	}
	return result, backupDir, nil
}

func (s *Server) createLabWorkspaceLocked(
	ctx context.Context,
	release labReleaseMetadata,
	releaseFetched bool,
	prepared []labPreparedPlatform,
	caseData []byte,
) (contracts.LabInstallResult, string, error) {
	if len(prepared) == 0 || caseData == nil {
		return contracts.LabInstallResult{}, "", errors.New("LAB_INSTALL_EMPTY")
	}
	if !releaseFetched {
		return contracts.LabInstallResult{}, "", errors.New("LAB_INSTALL_VERSION_UNAVAILABLE")
	}
	entries := map[string]labInstalledPlatform{}
	for _, item := range prepared {
		entries[item.platform] = item.entry
	}
	record := labInstallRecord{
		Version:   release.Version,
		Tag:       release.Tag,
		Case:      labExampleCase,
		Platforms: entries,
	}
	exampleBytes, _, err := mergeLabExampleUpdate(nil, false, labWorkspaceName, entries, nil)
	if err != nil {
		return contracts.LabInstallResult{}, "", err
	}
	blocks := map[string]string{}
	for _, item := range prepared {
		blocks[item.platform] = item.configBlock
	}
	configBytes, err := renderLabConfig(entries, blocks)
	if err != nil {
		return contracts.LabInstallResult{}, "", err
	}
	recordBytes, err := renderLabInstallRecord(record)
	if err != nil {
		return contracts.LabInstallResult{}, "", err
	}
	managed := managedWorkspaceRoot(s.Store.Root)
	if err := os.MkdirAll(managed, 0700); err != nil {
		return contracts.LabInstallResult{}, "", err
	}
	root, err := os.MkdirTemp(managed, "lab-")
	if err != nil {
		return contracts.LabInstallResult{}, "", err
	}
	if err := os.Chmod(root, 0700); err != nil {
		return contracts.LabInstallResult{}, "", errors.Join(err, os.RemoveAll(root))
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(root)
		}
	}()
	if err := installLabWorkspaceFiles(root, prepared, caseData, exampleBytes, configBytes, recordBytes); err != nil {
		return contracts.LabInstallResult{}, "", err
	}
	if err := checkManagedRoot(s.Store.Root, root); err != nil {
		return contracts.LabInstallResult{}, "", err
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return contracts.LabInstallResult{}, "", err
	}
	workspace, err := putWorkspaceWithVersion(ctx, s.Store, map[string]any{
		"name":  labWorkspaceName,
		"appId": labApplicationID,
		"apps":  labApps(entries),
	}, resolved, true, labExampleCase, release.Version)
	if err != nil {
		return contracts.LabInstallResult{}, "", err
	}
	committed = true
	return contracts.LabInstallResult{
		Workspace: workspace,
		Version:   release.Version,
		Tag:       release.Tag,
		Platforms: canonicalLabPlatforms(entries),
	}, "", nil
}

func installLabWorkspaceFiles(root string, prepared []labPreparedPlatform, caseData, exampleBytes, configBytes, recordBytes []byte) error {
	for _, item := range prepared {
		if err := ensureLabDirectory(root, path.Dir(item.entry.Artifact), 0755); err != nil {
			return err
		}
		target := filepath.Join(root, filepath.FromSlash(item.entry.Artifact))
		if err := os.Rename(item.artifactPath, target); err != nil {
			return err
		}
	}
	if err := ensureLabDirectory(root, path.Dir(labExampleCase), 0755); err != nil {
		return err
	}
	if err := writeLabExclusive(filepath.Join(root, filepath.FromSlash(labExampleCase)), caseData, 0644); err != nil {
		return err
	}
	files := []struct {
		name string
		data []byte
		dir  os.FileMode
		mode os.FileMode
	}{
		{labExampleManifest, exampleBytes, 0755, 0644},
		{labExampleConfig, configBytes, 0755, 0644},
		{labInstallRecordPath, recordBytes, 0700, 0600},
	}
	for _, file := range files {
		if err := ensureLabDirectory(root, path.Dir(file.name), file.dir); err != nil {
			return err
		}
		target := filepath.Join(root, filepath.FromSlash(file.name))
		if err := writeLabExclusive(target, file.data, file.mode); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) applyLabWorkspaceUpdate(
	ctx context.Context,
	workspace contracts.Workspace,
	updated contracts.Workspace,
	prepared []labPreparedPlatform,
	caseData, exampleBytes, configBytes, recordBytes []byte,
) (string, error) {
	targets := []string{}
	for _, item := range prepared {
		targets = append(targets, item.entry.Artifact)
	}
	if caseData != nil {
		targets = append(targets, labExampleCase)
	}
	if exampleBytes != nil {
		targets = append(targets, labExampleManifest)
	}
	if configBytes != nil {
		targets = append(targets, labExampleConfig)
	}
	if recordBytes != nil {
		targets = append(targets, labInstallRecordPath)
	}
	if len(targets) == 0 {
		return "", s.Store.Put(ctx, "workspace", updated.WorkspaceID, updated.WorkspaceID, updated)
	}
	managed := managedWorkspaceRoot(s.Store.Root)
	if err := os.MkdirAll(managed, 0700); err != nil {
		return "", err
	}
	backupDir, err := os.MkdirTemp(managed, ".lab-backup-")
	if err != nil {
		return "", err
	}
	if err := os.Chmod(backupDir, 0700); err != nil {
		return "", errors.Join(err, os.RemoveAll(backupDir))
	}
	for _, relative := range targets {
		if err := validateLabTargetParents(workspace.Root, relative); err != nil {
			return "", errors.Join(err, os.RemoveAll(backupDir))
		}
	}

	type backupMove struct {
		target string
		backup string
	}
	var moved []backupMove
	var created []string
	restore := func() error {
		var failures []error
		for index := len(created) - 1; index >= 0; index-- {
			if err := os.RemoveAll(created[index]); err != nil {
				failures = append(failures, err)
			}
		}
		for index := len(moved) - 1; index >= 0; index-- {
			if err := os.Rename(moved[index].backup, moved[index].target); err != nil {
				failures = append(failures, err)
			}
		}
		if len(failures) > 0 {
			return errors.Join(errors.New("LAB_INSTALL_ROLLBACK_FAILED"), errors.Join(failures...))
		}
		return nil
	}
	fail := func(cause error) (string, error) {
		if rollbackErr := restore(); rollbackErr != nil {
			return "", errors.Join(cause, rollbackErr)
		}
		return "", errors.Join(cause, os.RemoveAll(backupDir))
	}

	for _, relative := range targets {
		target := filepath.Join(workspace.Root, filepath.FromSlash(relative))
		if _, err := os.Lstat(target); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return fail(err)
		}
		backup := filepath.Join(backupDir, filepath.FromSlash(relative))
		if err := ensureLabDirectory(backupDir, path.Dir(relative), 0700); err != nil {
			return fail(err)
		}
		if err := os.Rename(target, backup); err != nil {
			return fail(err)
		}
		moved = append(moved, backupMove{target: target, backup: backup})
	}
	for _, item := range prepared {
		if err := ensureLabDirectoryTracked(workspace.Root, path.Dir(item.entry.Artifact), 0755, &created); err != nil {
			return fail(err)
		}
		target := filepath.Join(workspace.Root, filepath.FromSlash(item.entry.Artifact))
		if err := os.Rename(item.artifactPath, target); err != nil {
			return fail(err)
		}
		created = append(created, target)
	}
	if caseData != nil {
		if err := ensureLabDirectoryTracked(workspace.Root, path.Dir(labExampleCase), 0755, &created); err != nil {
			return fail(err)
		}
		target := filepath.Join(workspace.Root, filepath.FromSlash(labExampleCase))
		created = append(created, target)
		if err := writeLabExclusive(target, caseData, 0644); err != nil {
			return fail(err)
		}
	}
	type labWriteFile struct {
		name string
		data []byte
		dir  os.FileMode
		mode os.FileMode
	}
	files := []labWriteFile{}
	if exampleBytes != nil {
		files = append(files, labWriteFile{labExampleManifest, exampleBytes, 0755, 0644})
	}
	if configBytes != nil {
		files = append(files, labWriteFile{labExampleConfig, configBytes, 0755, 0644})
	}
	if recordBytes != nil {
		files = append(files, labWriteFile{labInstallRecordPath, recordBytes, 0700, 0600})
	}
	for _, file := range files {
		if err := ensureLabDirectoryTracked(workspace.Root, path.Dir(file.name), file.dir, &created); err != nil {
			return fail(err)
		}
		target := filepath.Join(workspace.Root, filepath.FromSlash(file.name))
		created = append(created, target)
		if err := writeLabExclusive(target, file.data, file.mode); err != nil {
			return fail(err)
		}
	}
	if err := s.Store.Put(ctx, "workspace", updated.WorkspaceID, updated.WorkspaceID, updated); err != nil {
		return fail(err)
	}
	return backupDir, nil
}

func ensureLabDirectory(root, relative string, mode os.FileMode) error {
	if relative == "" || relative == "." {
		return nil
	}
	if err := validLabRelativePath(relative); err != nil {
		return err
	}
	current := root
	for _, part := range strings.Split(relative, "/") {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			if err := os.Mkdir(current, mode); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return errors.New("LAB_WORKSPACE_PATH_INVALID")
		}
	}
	return nil
}

func ensureLabDirectoryTracked(root, relative string, mode os.FileMode, created *[]string) error {
	if relative == "" || relative == "." {
		return nil
	}
	if err := validLabRelativePath(relative); err != nil {
		return err
	}
	current := root
	for _, part := range strings.Split(relative, "/") {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			if err := os.Mkdir(current, mode); err != nil {
				return err
			}
			*created = append(*created, current)
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return errors.New("LAB_WORKSPACE_PATH_INVALID")
		}
	}
	return nil
}

func validateLabTargetParents(root, relative string) error {
	if err := validLabRelativePath(relative); err != nil {
		return err
	}
	parent := path.Dir(relative)
	if parent == "." {
		return nil
	}
	current := root
	for _, part := range strings.Split(parent, "/") {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return errors.New("LAB_WORKSPACE_PATH_INVALID")
		}
	}
	return nil
}

func writeLabExclusive(target string, data []byte, mode os.FileMode) error {
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return errors.Join(writeErr, closeErr)
	}
	return nil
}

func labApps(entries map[string]labInstalledPlatform) map[string]string {
	apps := map[string]string{}
	for platform, entry := range entries {
		apps[platform] = entry.AppID
	}
	return apps
}
