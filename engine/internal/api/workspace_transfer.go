package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/store"
)

const workspaceTransferManifest = "workspace.json"
const workspaceTransferBytes = 2 << 30

var workspaceImportSpecPattern = regexp.MustCompile(`(?:from\s+|import\s*|require\s*\(\s*|asset\s*\(\s*|data\.(?:json|csv)\s*\(\s*|context\.net\.replay\s*\(\s*)["']([^"']+)["']`)

type workspaceTransferFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type workspaceTransferManifestBody struct {
	// policy.dataScope is deliberately absent: the operator's resettable test
	// declaration is a local-only grant bound to this machine's workspace. It
	// never exports, and imports or directory installs start unclassified
	// until the operator redeclares the scope. Unknown manifest keys are
	// already rejected by the strict import decoder, so a smuggled grant
	// fails the whole import instead of silently activating.
	Applications   []contracts.Application `json:"applications,omitempty"`
	SchemaVersion  int                     `json:"schemaVersion"`
	Name           string                  `json:"name"`
	AppID          string                  `json:"appId,omitempty"`
	Apps           map[string]string       `json:"apps"`
	BackendOrigins []string                `json:"backendOrigins,omitempty"`
	SystemDialogs  string                  `json:"systemDialogs,omitempty"`
	CaptureHosts   []string                `json:"captureHosts,omitempty"`
	Files          []workspaceTransferFile `json:"files"`
}

func (s *Server) workspaceTransfer(ctx context.Context, r contracts.APIRequest) (any, error) {
	switch r.Method {
	case "workspace.export":
		workspaceID := str(r.Params, "workspaceId")
		if workspaceID == "" {
			workspaceID = r.WorkspaceID
		}
		if workspaceID == "" || workspaceID != strings.TrimSpace(workspaceID) {
			return nil, errors.New("WORKSPACE_ID_INVALID")
		}
		w, err := s.workspace(ctx, workspaceID)
		if err != nil {
			return nil, err
		}
		file, err := exportWorkspaceArchive(s.Store, w)
		if err != nil {
			return nil, err
		}
		return map[string]any{"path": file}, nil
	case "workspace.import":
		return importWorkspaceArchive(ctx, s.Store, str(r.Params, "path"), str(r.Params, "name"))
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func exportWorkspaceArchive(db *store.Store, w contracts.Workspace) (string, error) {
	root, err := filepath.EvalSymlinks(w.Root)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", errors.New("WORKSPACE_ROOT_REQUIRED")
	}
	files, err := collectWorkspaceTransferFiles(root)
	if err != nil {
		return "", err
	}
	manifest, err := workspaceManifest(w, files)
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s-%s.vilox-workspace.zip", store.ID("workspace-export"), time.Now().UTC().Format("20060102-150405"))
	target := filepath.Join(db.Root, "exports", name)
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return "", err
	}
	if err := writeWorkspaceArchive(target, root, files, manifest); err != nil {
		return "", err
	}
	return target, nil
}

func workspaceManifest(w contracts.Workspace, files []workspaceTransferFile) ([]byte, error) {
	body := workspaceTransferManifestBody{
		SchemaVersion:  1,
		Name:           w.Name,
		Applications:   w.Applications,
		AppID:          w.AppID,
		Apps:           maps.Clone(w.Apps),
		BackendOrigins: slices.Clone(w.BackendOrigins),
		SystemDialogs:  portableSystemDialogs(w.Policy),
		CaptureHosts:   slices.Clone(w.CaptureHosts),
		Files:          files,
	}
	raw, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func portableSystemDialogs(policy map[string]any) string {
	value, _ := policy["systemDialogs"].(string)
	if value == "manual" {
		return "manual"
	}
	return ""
}

// Installed packages place case.json beside the package entries. A file's
// Path is relative to the source package, its Target to the installed workspace.
func workspacePackageManifest(name string) bool {
	return path.Base(name) == casepkg.ManifestName && strings.HasPrefix(name, "cases/") && strings.Count(name, "/") == 2
}

func workspacePackageTargets(root, name string) (casepkg.Manifest, error) {
	manifest, err := casepkg.LoadManifest(filepath.Join(root, filepath.Dir(name)))
	if err != nil {
		return casepkg.Manifest{}, err
	}
	if path.Join("cases", manifest.ID, casepkg.ManifestName) != name {
		return casepkg.Manifest{}, fmt.Errorf("WORKSPACE_PACKAGE_ID_MISMATCH: %s", name)
	}
	for _, file := range manifest.Files {
		if !validWorkspaceTransferName(file.Target) {
			return casepkg.Manifest{}, fmt.Errorf("WORKSPACE_PACKAGE_PATH_INVALID: %s", file.Target)
		}
	}
	return manifest, nil
}

func collectWorkspaceTransferFiles(root string) ([]workspaceTransferFile, error) {
	include := map[string]bool{}
	workspaceRoot, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer workspaceRoot.Close()
	err = fs.WalkDir(workspaceRoot.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) && name == "." {
				return fs.SkipAll
			}
			return walkErr
		}
		if entry.IsDir() {
			switch entry.Name() {
			case "node_modules", "runs", ".vilox":
				return fs.SkipDir
			}
			if strings.HasPrefix(entry.Name(), ".") && name != "." {
				return fs.SkipDir
			}
			return nil
		}
		relative := filepath.ToSlash(name)
		if workspacePackageManifest(relative) {
			manifest, err := workspacePackageTargets(root, relative)
			if err != nil {
				return err
			}
			include[relative] = true
			for _, file := range manifest.Files {
				include[file.Target] = true
			}
		}
		if strings.HasSuffix(relative, ".vilox.ts") || strings.HasPrefix(relative, "mocks/") && (strings.HasSuffix(relative, ".mock.json") || path.Base(relative) == "scenes.json") {
			include[relative] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(filepath.Join(root, "vilox.config.ts")); err == nil && info.Mode().IsRegular() {
		include["vilox.config.ts"] = true
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	queue := slices.Sorted(maps.Keys(include))
	visited := map[string]bool{}
	for len(queue) > 0 {
		relative := queue[0]
		queue = queue[1:]
		if visited[relative] {
			continue
		}
		visited[relative] = true
		if !isWorkspaceTransferSource(relative) {
			continue
		}
		raw, err := readWorkspaceRegularFile(root, relative)
		if err != nil {
			return nil, err
		}
		for _, dependency := range workspaceImportSpecs(raw) {
			resolved, err := resolveWorkspaceTransferDependency(root, relative, dependency)
			if err == nil && !include[resolved] {
				include[resolved] = true
				queue = append(queue, resolved)
			}
		}
	}
	files := make([]workspaceTransferFile, 0, len(include))
	for _, relative := range slices.Sorted(maps.Keys(include)) {
		if sensitiveWorkspaceTransferName(relative) {
			continue
		}
		if !validWorkspaceTransferName(relative) {
			return nil, fmt.Errorf("WORKSPACE_EXPORT_PATH_INVALID: %s", relative)
		}
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(relative)))
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("WORKSPACE_TRANSFER_FILE_TYPE_INVALID: %s", relative)
		}
		files = append(files, workspaceTransferFile{Name: relative, Size: info.Size()})
	}
	return files, nil
}

func sensitiveWorkspaceTransferName(name string) bool {
	lower := strings.ToLower(name)
	for segment := range strings.SplitSeq(lower, "/") {
		if strings.HasPrefix(segment, ".") {
			return true
		}
	}
	switch path.Ext(lower) {
	case ".key", ".pem", ".p12", ".pfx", ".jks", ".keystore", ".mobileprovision", ".provisionprofile", ".cert", ".cer", ".crt", ".der", ".sig", ".csr", ".p7b", ".p7c", ".p7m", ".p7s":
		return true
	}
	return false
}

func isWorkspaceTransferSource(name string) bool {
	return strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".tsx") ||
		strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".mjs") || strings.HasSuffix(name, ".cjs")
}

func workspaceImportSpecs(raw []byte) []string {
	values := []string{}
	for _, match := range workspaceImportSpecPattern.FindAllSubmatch(raw, -1) {
		values = append(values, string(match[1]))
	}
	return values
}

func resolveWorkspaceTransferDependency(root, source, spec string) (string, error) {
	if strings.Contains(spec, "://") || filepath.IsAbs(spec) || strings.Contains(spec, `\`) {
		return "", errors.New("unsupported dependency")
	}
	var target string
	if strings.HasPrefix(spec, ".") {
		target = filepath.Join(filepath.Dir(filepath.FromSlash(source)), filepath.FromSlash(spec))
	} else if strings.HasPrefix(spec, "cases/") || strings.HasPrefix(spec, "mocks/") || strings.Contains(spec, "/") {
		target = filepath.FromSlash(spec)
	} else {
		return "", errors.New("unsupported dependency")
	}
	candidates := []string{target}
	if stem, ok := strings.CutSuffix(target, ".js"); ok {
		candidates = append(candidates, stem+".ts", stem+".tsx")
	}
	candidates = append(candidates,
		target+".ts", target+".tsx", target+".js", target+".mjs", target+".cjs", target+".json",
		filepath.Join(target, "index.ts"), filepath.Join(target, "index.js"),
	)
	for _, candidate := range candidates {
		clean := filepath.Clean(candidate)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
			continue
		}
		absolute := filepath.Join(root, clean)
		info, err := os.Stat(absolute)
		if err != nil || info.IsDir() {
			continue
		}
		return filepath.ToSlash(clean), nil
	}
	return "", os.ErrNotExist
}

func readWorkspaceRegularFile(root, relative string) ([]byte, error) {
	file, err := openWorkspaceRegularFile(root, relative)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

func openWorkspaceRegularFile(root, relative string) (*os.File, error) {
	absolute := filepath.Join(root, filepath.FromSlash(relative))
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, err
	}
	inside, err := filepath.Rel(root, resolved)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) || filepath.IsAbs(inside) {
		return nil, fmt.Errorf("WORKSPACE_PATH_ESCAPES_ROOT: %s", relative)
	}
	if !validWorkspaceTransferName(filepath.ToSlash(inside)) {
		return nil, fmt.Errorf("WORKSPACE_EXPORT_PATH_INVALID: %s", relative)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("WORKSPACE_TRANSFER_FILE_TYPE_INVALID: %s", relative)
	}
	return os.Open(resolved)
}

func workspaceRelativeName(root, file string) (string, error) {
	resolved, err := filepath.EvalSymlinks(file)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return "", fmt.Errorf("WORKSPACE_PATH_ESCAPES_ROOT: %s", file)
	}
	return filepath.ToSlash(relative), nil
}

func writeWorkspaceArchive(target, root string, files []workspaceTransferFile, manifest []byte) error {
	directory := filepath.Dir(target)
	temp, err := os.CreateTemp(directory, ".vilox-workspace-export-*.tmp")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	writer := zip.NewWriter(temp)
	entry, err := writer.Create(workspaceTransferManifest)
	if err != nil {
		writer.Close()
		temp.Close()
		return err
	}
	if _, err = entry.Write(manifest); err != nil {
		writer.Close()
		temp.Close()
		return err
	}
	for _, item := range files {
		source, err := openWorkspaceRegularFile(root, item.Name)
		if err != nil {
			writer.Close()
			temp.Close()
			return err
		}
		entry, err = writer.Create(item.Name)
		if err != nil {
			source.Close()
			writer.Close()
			temp.Close()
			return err
		}
		written, copyErr := io.Copy(entry, source)
		closeErr := source.Close()
		if copyErr != nil {
			writer.Close()
			temp.Close()
			return copyErr
		}
		if written != item.Size {
			writer.Close()
			temp.Close()
			return errors.New("WORKSPACE_EXPORT_SIZE_CHANGED")
		}
		if closeErr != nil {
			writer.Close()
			temp.Close()
			return closeErr
		}
	}
	if err = writer.Close(); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Chmod(0600); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	if err = os.Link(name, target); err != nil {
		return err
	}
	return nil
}

func importWorkspaceArchive(ctx context.Context, db *store.Store, archive, requestedName string) (contracts.Workspace, error) {
	if archive == "" {
		return contracts.Workspace{}, errors.New("WORKSPACE_IMPORT_PATH_REQUIRED")
	}
	resolvedArchive, err := filepath.EvalSymlinks(archive)
	if err != nil {
		return contracts.Workspace{}, err
	}
	info, err := os.Stat(resolvedArchive)
	if err != nil || info.IsDir() {
		return contracts.Workspace{}, errors.New("WORKSPACE_IMPORT_ARCHIVE_INVALID")
	}
	reader, err := zip.OpenReader(resolvedArchive)
	if err != nil {
		return contracts.Workspace{}, err
	}
	defer reader.Close()
	manifest, err := readWorkspaceTransferManifest(reader)
	if err != nil {
		return contracts.Workspace{}, err
	}
	entries, err := validateWorkspaceTransferContents(reader, manifest)
	if err != nil {
		return contracts.Workspace{}, err
	}
	name := strings.TrimSpace(requestedName)
	if name == "" {
		name = strings.TrimSpace(manifest.Name)
	}
	if name == "" {
		return contracts.Workspace{}, errors.New("WORKSPACE_NAME_REQUIRED")
	}
	managedRoot := managedWorkspaceRoot(db.Root)
	if err := os.MkdirAll(managedRoot, 0700); err != nil {
		return contracts.Workspace{}, err
	}
	root, err := os.MkdirTemp(managedRoot, "workspace-")
	if err != nil {
		return contracts.Workspace{}, err
	}
	if err := os.Chmod(root, 0700); err != nil {
		_ = os.RemoveAll(root)
		return contracts.Workspace{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(root)
		}
	}()
	if err := writeImportedWorkspaceFiles(root, entries); err != nil {
		return contracts.Workspace{}, err
	}
	var missing []string
	for _, item := range manifest.Files {
		if !workspacePackageManifest(item.Name) {
			continue
		}
		pkg, err := workspacePackageTargets(root, item.Name)
		if err != nil {
			return contracts.Workspace{}, err
		}
		for _, file := range pkg.Files {
			if entries[file.Target] == nil {
				return contracts.Workspace{}, fmt.Errorf("WORKSPACE_IMPORT_FILE_MISSING: %s", file.Target)
			}
		}
		missing = append(missing, pkg.ID)
	}
	params := map[string]any{
		"name":           name,
		"applications":   manifest.Applications,
		"appId":          manifest.AppID,
		"apps":           manifest.Apps,
		"backendOrigins": manifest.BackendOrigins,
		"captureHosts":   manifest.CaptureHosts,
	}
	if manifest.SystemDialogs != "" {
		params["policy"] = map[string]any{"systemDialogs": manifest.SystemDialogs}
	}
	workspace, err := createManagedWorkspace(ctx, db, params, root)
	if err != nil {
		return contracts.Workspace{}, err
	}
	committed = true
	// The new workspace has no local catalog selections. Report what must
	// be bound without persisting the receipt or copying source permissions.
	workspace.MissingCaseBindings = missing
	return workspace, nil
}

func readWorkspaceTransferManifest(reader *zip.ReadCloser) (workspaceTransferManifestBody, error) {
	var manifest workspaceTransferManifestBody
	seen := false
	for _, file := range reader.File {
		if file.Name != workspaceTransferManifest {
			continue
		}
		if seen {
			return manifest, errors.New("WORKSPACE_IMPORT_MANIFEST_INVALID")
		}
		seen = true
		data, err := readWorkspaceZipFile(file)
		if err != nil {
			return manifest, err
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&manifest); err != nil || decoder.Decode(new(any)) != io.EOF {
			return manifest, errors.New("WORKSPACE_IMPORT_MANIFEST_INVALID")
		}
	}
	if !seen || manifest.SchemaVersion != 1 {
		return manifest, errors.New("WORKSPACE_IMPORT_MANIFEST_INVALID")
	}
	return manifest, nil
}

func validateWorkspaceTransferContents(reader *zip.ReadCloser, manifest workspaceTransferManifestBody) (map[string]*zip.File, error) {
	expected := map[string]workspaceTransferFile{}
	total := int64(0)
	for _, item := range manifest.Files {
		if !validWorkspaceTransferName(item.Name) {
			return nil, errors.New("WORKSPACE_IMPORT_PATH_INVALID")
		}
		if _, exists := expected[item.Name]; exists {
			return nil, errors.New("WORKSPACE_IMPORT_MANIFEST_INVALID")
		}
		if item.Size < 0 || item.Size > workspaceTransferBytes {
			return nil, errors.New("WORKSPACE_IMPORT_TOO_LARGE")
		}
		total += item.Size
		if total > workspaceTransferBytes {
			return nil, errors.New("WORKSPACE_IMPORT_TOO_LARGE")
		}
		expected[item.Name] = item
	}
	contents := map[string]*zip.File{}
	for _, file := range reader.File {
		name := file.Name
		if name == workspaceTransferManifest {
			continue
		}
		if file.FileInfo().IsDir() {
			continue
		}
		if file.Mode()&os.ModeSymlink != 0 || file.Mode()&os.ModeType != 0 || !validWorkspaceTransferName(name) {
			return nil, errors.New("WORKSPACE_IMPORT_PATH_INVALID")
		}
		item, exists := expected[name]
		if !exists {
			return nil, errors.New("WORKSPACE_IMPORT_UNEXPECTED_FILE")
		}
		if uint64(item.Size) != file.UncompressedSize64 {
			return nil, errors.New("WORKSPACE_IMPORT_SIZE_MISMATCH")
		}
		if _, exists := contents[name]; exists {
			return nil, errors.New("WORKSPACE_IMPORT_UNEXPECTED_FILE")
		}
		contents[name] = file
	}
	for name := range expected {
		if _, exists := contents[name]; !exists {
			return nil, errors.New("WORKSPACE_IMPORT_FILE_MISSING")
		}
	}
	return contents, nil
}

func validWorkspaceTransferName(name string) bool {
	if name == "" || name == "." || path.IsAbs(name) || !filepath.IsLocal(filepath.FromSlash(name)) || strings.Contains(name, `\`) {
		return false
	}
	if path.Clean(name) != name || name == workspaceTransferManifest || sensitiveWorkspaceTransferName(name) {
		return false
	}
	segments := strings.Split(name, "/")
	first, _, _ := strings.Cut(name, "/")
	switch first {
	case ".vilox", "imported":
		return false
	}
	if slices.Contains(segments, "node_modules") || slices.Contains(segments, "runs") {
		return false
	}
	return true
}

func readWorkspaceZipFile(file *zip.File) ([]byte, error) {
	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(io.LimitReader(reader, workspaceTransferBytes+1))
}

func writeImportedWorkspaceFiles(root string, contents map[string]*zip.File) error {
	base, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer base.Close()
	for _, name := range slices.Sorted(maps.Keys(contents)) {
		if err := base.MkdirAll(path.Dir(name), 0700); err != nil {
			return err
		}
		file, err := base.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		input, openErr := contents[name].Open()
		if openErr != nil {
			file.Close()
			return openErr
		}
		written, copyErr := io.Copy(file, io.LimitReader(input, int64(contents[name].UncompressedSize64)+1))
		closeInputErr := input.Close()
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeInputErr != nil {
			return closeInputErr
		}
		if written != int64(contents[name].UncompressedSize64) {
			return errors.New("WORKSPACE_IMPORT_SIZE_MISMATCH")
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}
